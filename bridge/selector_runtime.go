package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"time"
)

type selectorPositions map[string]string

// No cached credentials or outbound parameters are returned to callers.
type controllerGroup struct {
	Now string   `json:"now"`
	All []string `json:"all"`
}

func selectorRequest(ctx context.Context, pid int, config []byte, group, selection string) (map[string]controllerGroup, error) {
	var parsed headlessCoreConfig
	if err := json.Unmarshal(config, &parsed); err != nil {
		return nil, err
	}
	api := parsed.Experimental.ClashAPI
	address, port, err := localController(api.ExternalController)
	if err != nil || !ownsLocalController(ctx, pid, port) {
		return nil, errors.New("unverified core controller")
	}
	path := "http://" + address + "/proxies"
	method := http.MethodGet
	var body io.Reader
	if group != "" {
		path += "/" + url.PathEscape(group)
		raw, _ := json.Marshal(map[string]string{"name": selection})
		method, body = http.MethodPut, bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if api.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+api.Secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("controller returned %d", resp.StatusCode)
	}
	if body != nil {
		return nil, nil
	}
	var doc struct {
		Proxies map[string]controllerGroup `json:"proxies"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&doc); err != nil {
		return nil, err
	}
	return doc.Proxies, nil
}

// Read the actual selections in one request. Process ownership must be
// established for every read, including the one following a restart.
func readSelections(pid int, config []byte) (selectorPositions, error) {
	var doc struct {
		Outbounds []struct {
			Tag       string
			Type      string
			Outbounds []string
		}
	}
	if err := json.Unmarshal(config, &doc); err != nil {
		return nil, err
	}
	out := selectorPositions{}
	var proxies map[string]controllerGroup
	for _, g := range doc.Outbounds {
		if g.Type != "selector" {
			continue
		}
		if proxies == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var err error
			proxies, err = selectorRequest(ctx, pid, config, "", "")
			if err != nil {
				return nil, err
			}
		}
		p, ok := proxies[g.Tag]
		if !ok || g.Tag == "" || p.Now == "" || !slices.Contains(g.Outbounds, p.Now) || !slices.Equal(p.All, g.Outbounds) || out[g.Tag] != "" {
			return nil, errors.New("unable to verify selector members")
		}
		out[g.Tag] = p.Now
	}
	return out, nil
}

func positionStamp(s coreApplySnapshot, p selectorPositions) string {
	data, _ := json.Marshal([]any{s.PID, s.Started, s.Active, s.Runtime, p})
	return digestBytes(data)
}

// An empty stamp means the core could not be verified when the download began.
func (a *App) selectionStamp() string {
	s, err := a.applySnapshot()
	if err != nil {
		return ""
	}
	active, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if err != nil || digestBytes(active) != s.Active {
		return ""
	}
	p, err := readSelections(s.PID, active)
	if err != nil {
		return ""
	}
	return positionStamp(s, p)
}

// Apply only explicitly approved selections, from inner groups to outer
// groups. Automatic application never changes selections via PUT.
func applySelectedMembers(pid int, config []byte, changes selectorPositions) error {
	if len(changes) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	current, err := readSelections(pid, config)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var choose func(string) error
	choose = func(tag string) error {
		value, ok := changes[tag]
		if !ok || seen[tag] {
			return nil
		}
		seen[tag] = true
		if err := choose(value); err != nil {
			return err
		}
		if current[tag] == value {
			return nil
		}
		_, err := selectorRequest(ctx, pid, config, tag, value)
		return err
	}
	tags := make([]string, 0, len(changes))
	for tag := range changes {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		if err := choose(tag); err != nil {
			return err
		}
	}
	return nil
}
