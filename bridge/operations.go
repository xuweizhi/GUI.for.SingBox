package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

type operation struct {
	Summary     *subscriptionOutcome `json:"summary,omitempty"`
	ID          string               `json:"id"`
	Kind        string               `json:"kind"`
	State       string               `json:"state"`
	Phase       string               `json:"phase"`
	Revision    uint64               `json:"revision"`
	Started     int64                `json:"startedAt"`
	Finished    int64                `json:"finishedAt,omitempty"`
	Cancellable bool                 `json:"cancellable"`
	Completed   int                  `json:"completed,omitempty"`
	Total       int                  `json:"total,omitempty"`
	Failed      int                  `json:"failed,omitempty"`
	Code        string               `json:"resultCode,omitempty"`
}
type operationEntry struct {
	operation
	owner, key, digest string
	ctx                context.Context
	cancel             context.CancelFunc
	detail             any // immutable snapshots, available only to the initiating session
}
type operationList struct {
	Instance string      `json:"instance"`
	Revision uint64      `json:"revision"`
	Items    []operation `json:"items"`
}
type operationRegistry struct {
	mu       sync.Mutex
	entries  map[string]*operationEntry
	version  uint64
	instance string
	app      *App
	wg       sync.WaitGroup
	closed   bool
}

func (a *App) operations() *operationRegistry {
	a.opsOnce.Do(func() {
		a.ops = &operationRegistry{entries: map[string]*operationEntry{}, instance: rand.Text(), app: a}
	})
	return a.ops
}
func (r *operationRegistry) prune() {
	var done []*operationEntry
	now := time.Now().UnixMilli()
	for id, o := range r.entries {
		if o.Finished == 0 {
			continue
		}
		if now-o.Finished > 30*60_000 {
			delete(r.entries, id)
			continue
		}
		if now-o.Finished > 5*60_000 {
			o.detail = nil
		}
		done = append(done, o)
	}
	if len(done) > 100 {
		sort.Slice(done, func(i, j int) bool { return done[i].Finished > done[j].Finished })
		for _, o := range done[100:] {
			delete(r.entries, o.ID)
		}
	}
}
func (r *operationRegistry) publish(o *operationEntry) {
	r.version++
	o.Revision = r.version
	// emit outside the registry lock, including synchronous local listeners.
	id, v := o.ID, r.version
	go r.app.EventsEmit("operationChanged", r.instance, id, v)
}
func (r *operationRegistry) begin(who *webIdentity, kind, key string, input any, cancellable bool) (*operationEntry, bool, error) {
	ctx := context.Background()
	owner := ""
	if who != nil {
		ctx = who.ctx
		owner = who.owner
		if key == "" || len(key) > 128 || ctx.Err() != nil {
			return nil, false, errors.New("invalid request")
		}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, false, err
	}
	hash := digestBytes(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	if r.closed {
		return nil, false, errors.New("service stopping")
	}
	active := 0
	for _, o := range r.entries {
		if key != "" && o.key == key && o.owner == owner && o.Kind == kind {
			if hash != o.digest {
				return nil, false, errors.New("request id reused")
			}
			return o, false, nil
		}
		if o.Finished == 0 {
			active++
		}
	}
	if active >= 32 && who != nil {
		return nil, false, errors.New("busy")
	}
	ctx, cancel := context.WithCancel(ctx)
	o := &operationEntry{operation: operation{ID: rand.Text(), Kind: kind, State: "queued", Phase: "preparing", Cancellable: cancellable, Started: time.Now().UnixMilli()}, owner: owner, ctx: ctx, cancel: cancel, key: key, digest: hash}
	r.entries[o.ID] = o
	r.wg.Add(1)
	r.publish(o)
	return o, true, nil
}
func (r *operationRegistry) progress(o *operationEntry, phase string, detail any, total, completed int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o == nil || o.Finished != 0 || o.State == "cancelling" {
		return
	}
	o.State = "running"
	o.Phase = phase
	o.Total = total
	o.Completed = completed
	if detail != nil {
		o.detail = detail
	}
	r.publish(o)
}

// Enter a non-interruptible file switch. Cancellation wins until this point.
func (r *operationRegistry) commit(o *operationEntry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o.ctx.Err() != nil || r.closed || o.Finished != 0 {
		return false
	}
	o.Cancellable = false
	o.Phase = "switching"
	r.publish(o)
	return true
}
func (r *operationRegistry) finish(o *operationEntry, state, code string, failed int) {
	r.complete(o, state, code, failed, nil)
}

func (r *operationRegistry) finishSubscription(o *operationEntry, summary *subscriptionOutcome) {
	r.complete(o, summary.State, summary.Code, summary.Counts.Failed, summary)
}

func (r *operationRegistry) complete(o *operationEntry, state, code string, failed int, summary *subscriptionOutcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o == nil || o.Finished != 0 {
		return
	}
	if o.Cancellable && o.ctx.Err() != nil {
		state = "cancelled"
		code = "cancelled"
	}
	o.Summary = summary
	o.State = state
	o.Code = code
	o.Failed = failed
	o.Phase = "done"
	o.Cancellable = false
	o.Finished = time.Now().UnixMilli()
	o.cancel()
	r.publish(o)
	r.prune()
	r.wg.Done()
}
func (r *operationRegistry) shutdown() {
	r.mu.Lock()
	r.closed = true
	for _, o := range r.entries {
		if o.Cancellable {
			o.cancel()
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
}
func (r *operationRegistry) rpc(req rpcRequest) (any, error) {
	if req.identity == nil {
		return nil, errors.New("session required")
	}
	owner := req.identity.owner
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	if req.Method == "ListOperations" {
		active := false
		if len(req.Args) > 0 {
			if err := decodeRPCArgs(req.Args, &active); err != nil {
				return nil, err
			}
		}
		out := operationList{r.instance, r.version, []operation{}}
		for _, o := range r.entries {
			if (o.owner == "" || o.owner == owner || o.Kind == "coreUpgrade") && (!active || o.Finished == 0) {
				item := o.operation
				if o.owner != owner {
					item.Cancellable = false
				}
				out.Items = append(out.Items, item)
			}
		}
		sort.Slice(out.Items, func(i, j int) bool {
			if out.Items[i].Started == out.Items[j].Started {
				return out.Items[i].Revision > out.Items[j].Revision
			}
			return out.Items[i].Started > out.Items[j].Started
		})
		return out, nil
	}
	var id string
	if err := decodeRPCArgs(req.Args, &id); err != nil {
		return nil, err
	}
	o := r.entries[id]
	if o == nil || o.owner != owner && o.owner != "" && o.Kind != "coreUpgrade" {
		if req.Method == "GetSubscriptionWorkflowResult" {
			return nil, errors.New("workflowResultExpired")
		}
		return nil, errors.New("operation expired")
	}
	switch req.Method {
	case "CancelOperation":
		if o.Finished != 0 {
			return "finished", nil
		}
		if o.owner != owner || !o.Cancellable {
			return "locked", nil
		}
		o.State = "cancelling"
		o.cancel()
		r.publish(o)
		return "accepted", nil
	case "GetSubscriptionWorkflowResult":
		if o.Kind == workflowKind && o.owner == owner && o.detail == nil && o.Finished == 0 {
			return workflowResult{Items: []workflowItemResult{}}, nil
		}
		if o.Kind != workflowKind || o.owner != owner || o.detail == nil {
			return nil, errors.New("workflowResultExpired")
		}
		return o.detail, nil
	case "GetNodeProbeResult":
		if o.Kind != "nodeProbe" || o.owner != owner {
			return nil, errors.New("operation expired")
		}
		return o.detail, nil
	}
	item := o.operation
	if o.owner != owner {
		item.Cancellable = false
	}
	return item, nil
}
