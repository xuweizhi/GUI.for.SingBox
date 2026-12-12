package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestOperationsOwnershipAndCancellation(t *testing.T) {
	reg := NewApp().operations()
	defer reg.shutdown()
	who := &webIdentity{owner: "A", ctx: t.Context()}
	other := &webIdentity{owner: "B", ctx: t.Context()}
	op, fresh, err := reg.begin(who, "nodeProbe", "1", "input", true)
	if err != nil || !fresh {
		t.Fatal(err)
	}
	defer reg.finish(op, "failed", "", 1)
	again, fresh, e := reg.begin(who, "nodeProbe", "1", "input", true)
	if e != nil || fresh || again != op {
		t.Fatal("non-idempotent request")
	}
	if _, _, e = reg.begin(who, "nodeProbe", "1", "different", true); e == nil {
		t.Fatal("key reused")
	}
	reg.progress(op, "udp", probeReport{Proxy: "private"}, 3, 1)
	rpc := func(id *webIdentity, method string) (any, error) {
		raw, _ := json.Marshal(op.ID)
		return reg.rpc(rpcRequest{identity: id, Method: method, Args: []json.RawMessage{raw}})
	}
	for _, method := range []string{"GetNodeProbeResult", "CancelOperation", "GetOperation"} {
		if _, e = rpc(other, method); e == nil {
			t.Fatal("cross-session visibility")
		}
	}
	if op.ctx.Err() != nil {
		t.Fatal("invalid cancellation")
	}
	if response, e := rpc(who, "CancelOperation"); response != "accepted" || e != nil || op.ctx.Err() == nil || reg.commit(op) {
		t.Fatal(response, e)
	}
	reg.finish(op, "succeeded", "", 0)
	if op.State != "cancelled" || op.Finished == 0 {
		t.Fatal(op.State)
	}
	op.Finished = time.Now().Add(-6 * time.Minute).UnixMilli()
	if detail, e := rpc(who, "GetNodeProbeResult"); e != nil || detail != nil {
		t.Fatal("retention")
	}
	ctx, cancel := context.WithCancel(t.Context())
	who.ctx = ctx
	op, _, _ = reg.begin(who, "coreUpgrade", "1", nil, true)
	defer reg.finish(op, "failed", "", 1)
	if !reg.commit(op) {
		t.Fatal("commit")
	}
	cancel()
	if result, _ := rpc(who, "CancelOperation"); result != "locked" {
		t.Fatal(result)
	}
	reg.finish(op, "succeeded", "installed", 0)
	if op.State != "succeeded" {
		t.Fatal(op.State)
	}
}

func TestOperationsConcurrentRegistration(t *testing.T) {
	reg := NewApp().operations()
	who := &webIdentity{owner: "user", ctx: t.Context()}
	var wg sync.WaitGroup
	for i := range 125 {
		wg.Go(func() {
			o, _, err := reg.begin(who, "nodeProbe", fmt.Sprint(i), i, true)
			if err != nil {
				return
			}
			reg.progress(o, "checking", nil, 1, 0)
			reg.finish(o, "succeeded", "", 0)
		})
	}
	wg.Wait()
	reg.shutdown()
	if len(reg.entries) > 100 || len(reg.entries) < 1 {
		t.Fatal(len(reg.entries))
	}
	if _, _, err := reg.begin(who, "nodeProbe", "new", 0, true); err == nil {
		t.Fatal("accepted after shutdown")
	}
}
