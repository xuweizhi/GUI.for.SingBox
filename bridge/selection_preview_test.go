package bridge

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

const previewOp = "71-81-91-10"
const previewDoc = `{"experimental":{"clash_api":{"secret":"preview-only"}}}`

func makeSelectionPreview(t *testing.T, ctx context.Context) (*App, string) {
	t.Helper()
	backendFixtureBase(t)
	a := NewApp()
	stage := stagedConfig(previewOp)
	backendFixtureWrite(t, stage, previewDoc)
	plan := &selectorPlan{Review: &selectionReview{}}
	req := coreApplyRequest{Operation: previewOp, owner: "session", session: ctx}
	if a.approveSelection(plan, req, []byte(previewDoc), nil) || plan.Review.Token == "" {
		t.Fatal("missing approval")
	}
	if err := a.retainSelectionPreview(previewOp, privatePreviewInfo(stage)); err != nil {
		t.Fatal(err)
	}
	marker := backendFixtureRead(t, previewMarker(previewOp))
	if len(marker) != 64 || strings.Contains(marker, "preview-only") || strings.Contains(marker, plan.Review.Token) {
		t.Fatal("unexpected recovery marker")
	}
	return a, plan.Review.Token
}

func TestSelectionPreviewLifecycle(t *testing.T) {
	for _, scenario := range []string{"expired", "logged out", "shutdown", "restart", "cancel", "legacy cancel"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "restart" && runtime.GOOS != "linux" {
				t.Skip("requires instance locking")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, token := makeSelectionPreview(t, ctx)
			stage := stagedConfig(previewOp)
			backendFixtureWrite(t, headlessCoreConfigFilePath, "live")
			unknown := stagedConfig("0-0-0-0")
			backendFixtureWrite(t, unknown, "unregistered")
			a.cleanupOrphanSelections()
			a.sweepSelectionTickets(time.Now())
			if backendFixtureRead(t, stage) != previewDoc || len(a.selectionTickets) != 1 {
				t.Fatal("removed an active preview")
			}
			switch scenario {
			case "expired":
				a.sweepSelectionTickets(a.selectionTickets[previewOp].until)
			case "logged out":
				cancel()
				a.sweepSelectionTickets(time.Now())
			case "shutdown":
				a.closeSelectionTickets()
			case "restart":
				a = NewApp()
				a.cleanupOrphanSelections()
			case "legacy cancel":
				if !a.RemoveFile(stage).Flag {
					t.Fatal("cancel failed")
				}
				a.sweepSelectionTickets(time.Now())
			case "cancel":
				discard := func(owner, token string) error {
					op, _ := json.Marshal(previewOp)
					key, _ := json.Marshal(token)
					_, err := a.dispatchRPCCall(rpcRequest{Method: "DiscardSelectionPreview", identity: &webIdentity{owner: owner, ctx: ctx}, Args: []json.RawMessage{op, key}})
					return err
				}
				if discard("other", token) == nil || discard("session", "wrong") == nil || backendFixtureRead(t, stage) != previewDoc {
					t.Fatal("accepted another session or token")
				}
				if err := discard("session", token); err != nil {
					t.Fatal(err)
				}
				if err := discard("session", token); err != nil {
					t.Fatal("not idempotent", err)
				}
			}
			for _, path := range []string{stage, previewMarker(previewOp)} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("failed to reclaim %s: %v", path, err)
				}
			}
			if len(a.selectionTickets) != 0 || backendFixtureRead(t, headlessCoreConfigFilePath) != "live" || backendFixtureRead(t, unknown) != "unregistered" {
				t.Fatal("invalid ticket or unrelated file removed")
			}
		})
	}
}

func TestSelectionPreviewPreservesReplacements(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires instance locking and inode ownership")
	}
	for _, kind := range []string{"new contents", "identical replacement", "symlink", "hardlink", "permissions", "unowned", "invalid marker", "directory", "marker symlink"} {
		t.Run(kind, func(t *testing.T) {
			a, token := makeSelectionPreview(t, context.Background())
			stage, marker := stagedConfig(previewOp), previewMarker(previewOp)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			backendFixtureWrite(t, headlessCoreConfigFilePath, previewDoc)
			switch kind {
			case "new contents":
				backendFixtureWrite(t, stage, "other")
			case "identical replacement":
				check(atomicWriteFile(stage, []byte(previewDoc), 0600))
			case "symlink":
				check(os.Remove(stage))
				check(os.Symlink(resolvePath(headlessCoreConfigFilePath), stage))
			case "directory":
				check(os.Remove(stage))
				check(os.Mkdir(stage, 0700))
			case "hardlink":
				check(os.Link(stage, stage+".link"))
			case "permissions":
				check(os.Chmod(stage, 0644))
			case "unowned":
				if os.Geteuid() != 0 {
					t.Skip("requires changing the fixture UID")
				}
				check(os.Chown(stage, 65534, -1))
			case "invalid marker":
				backendFixtureWrite(t, marker, "invalid")
			case "marker symlink":
				check(os.Rename(marker, marker+".old"))
				check(os.Symlink(marker+".old", marker))
			}
			if kind == "identical replacement" {
				_, err := a.applyCandidate(coreApplyRequest{owner: "session", Operation: previewOp, Approval: &selectionApproval{Token: token}})
				if err == nil || err.Error() != "approvalExpired" {
					t.Fatal("accepted replacement", err)
				}
			}
			if kind == "new contents" {
				check(a.discardSelectionPreview("session", previewOp, token))
			}
			NewApp().cleanupOrphanSelections()
			if _, err := os.Lstat(stage); err != nil || backendFixtureRead(t, headlessCoreConfigFilePath) != previewDoc {
				t.Fatalf("unsafe recovery for %s: %v", kind, err)
			}
		})
	}
}
