package deliver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreDirectSendUsesTerminalNotSnapshot(t *testing.T) {
	for _, snapshot := range []string{"t2@100:42:77", "t2"} {
		t.Run(snapshot, func(t *testing.T) {
			f := coreSetup(t)
			body := "exact\n'quoted' $(never)\n"
			if err := f.h.SendDirect(context.Background(), "gm", snapshot, body); err != nil {
				t.Fatal(err)
			}
			calls := f.calls(t)
			if !strings.Contains(calls, "send\x00--json\x00--\x00t2\x00"+body+"\x00") || strings.Contains(calls, "@100:42:77") {
				t.Fatalf("hc must receive only the actual terminal address: %q", calls)
			}
			if strings.Count(calls, "send\x00") != 1 || strings.Contains(calls, "--force") || strings.Contains(calls, "--wait") {
				t.Fatal(calls)
			}
		})
	}
}

func TestCoreDirectSendRejectsInvalidSnapshotsWithoutHC(t *testing.T) {
	for _, snapshot := range []string{"", "--help", "box/t2", "t2@", "t2@abc", "t2@100:42", "t2@0:42:77", "t2@100:42:77@bad", "t2@100:42:77\n"} {
		t.Run(snapshot, func(t *testing.T) {
			f := coreSetup(t)
			if err := f.h.SendDirect(context.Background(), "gm", snapshot, "body"); err == nil {
				t.Fatal("invalid snapshot accepted")
			}
			if _, err := os.Stat(filepath.Join(f.dir, "calls")); !os.IsNotExist(err) {
				t.Fatal("hc invoked for invalid snapshot", err)
			}
		})
	}
}

func TestCoreDirectSendRejectsChangedIdentity(t *testing.T) {
	changes := map[string]map[string]any{
		"role":            {"name": "reviewer"},
		"created":         {"created_ms": 101},
		"terminal-pid":    {"pid": 43},
		"foreground-pid":  {"foreground": map[string]any{"cwd": "REPLACE", "pid": 78}},
		"outside-root":    {"foreground": map[string]any{"cwd": "/", "pid": 77}},
		"finished":        {"state": "finished"},
		"missing-session": {"status": nil},
		"missing-turn":    {"turn": nil},
		"wrong-address":   {"address": "t3"},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := coreSetup(t)
			if name == "foreground-pid" {
				change["foreground"].(map[string]any)["cwd"] = filepath.Join(f.dir, "agents", "shared")
			}
			for key, value := range change {
				f.terminal[key] = value
			}
			f.write(t, "get", f.terminal)
			if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err == nil {
				t.Fatal("changed identity accepted")
			}
			if strings.Contains(f.calls(t), "send\x00") {
				t.Fatal("sent to changed identity")
			}
		})
	}
}

func TestCoreDirectSendRejectsMissingOrReplacementSeat(t *testing.T) {
	for _, terminals := range []any{[]any{}, []any{map[string]any{"address": "t3", "state": "live"}}} {
		f := coreSetup(t)
		f.write(t, "ls", map[string]any{"terminals": terminals})
		if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err == nil {
			t.Fatal("missing or replacement seat accepted")
		}
		if strings.Contains(f.calls(t), "send\x00") {
			t.Fatal("sent to missing or replacement seat")
		}
	}
}

func TestCoreDirectSendRechecksAfterDiscovery(t *testing.T) {
	for _, mode := range []string{"missing", "role", "generation", "turn"} {
		t.Run(mode, func(t *testing.T) {
			f := coreSetup(t)
			script, err := os.ReadFile(f.h.Binary)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "role":
				f.terminal["name"] = "reviewer"
			case "generation":
				f.terminal["pid"] = 43
			case "turn":
				f.terminal["turn"] = 5
			}
			f.write(t, "changed", f.terminal)
			second := "cat " + shellQuote(filepath.Join(f.dir, "changed.json")) + "; exit"
			if mode == "missing" {
				second = "exit 3"
			}
			// 第一次 get 供探索，第二次 get 模擬送出前的變化。
			counter := shellQuote(filepath.Join(f.dir, "got-once"))
			changed := strings.Replace(string(script), "get) cat ", "get) if [ -f "+counter+" ]; then "+second+"; fi; touch "+counter+"; cat ", 1)
			if err := os.WriteFile(f.h.Binary, []byte(changed), 0700); err != nil {
				t.Fatal(err)
			}
			if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err == nil {
				t.Fatal("changed terminal accepted")
			}
			if strings.Contains(f.calls(t), "send\x00") {
				t.Fatal("sent after terminal changed")
			}
		})
	}
}

func TestCoreDirectSendRejectsAmbiguousRoles(t *testing.T) {
	f := coreSetup(t)
	f.write(t, "ls", map[string]any{"terminals": []any{
		map[string]any{"address": "t2", "state": "live"},
		map[string]any{"address": "t3", "state": "live"},
	}})
	f.terminal["address"] = "t3"
	f.write(t, "other", f.terminal)
	script, err := os.ReadFile(f.h.Binary)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(script), "get) cat ", "get) if [ \"$4\" = t3 ]; then cat "+shellQuote(filepath.Join(f.dir, "other.json"))+"; exit; fi; cat ", 1)
	if err := os.WriteFile(f.h.Binary, []byte(changed), 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err == nil || !strings.Contains(err.Error(), "matched 2 seats") {
		t.Fatal("ambiguous role was not rejected", err)
	}
	if strings.Contains(f.calls(t), "send\x00") {
		t.Fatal("sent to ambiguous role")
	}
}

func TestCoreDirectSendRequiresStructuredConfirmation(t *testing.T) {
	for _, value := range []any{nil, map[string]any{}, map[string]any{"turn": 4, "status": "idle"}, map[string]any{"turn": 5, "status": "idle", "started": true}, map[string]any{"turn": 4, "status": "idle", "started": true, "error": "failed"}} {
		f := coreSetup(t)
		f.write(t, "send", value)
		if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err == nil {
			t.Fatal("invalid confirmation accepted", value)
		}
	}
	f := coreSetup(t)
	f.terminal["status"] = map[string]any{"app": "pi", "state": "done"}
	f.write(t, "get", f.terminal)
	f.write(t, "send", map[string]any{"turn": 4, "status": "working", "started": false})
	if err := f.h.SendDirect(context.Background(), "gm", "t2@100:42:77", "body"); err != nil {
		t.Fatal("done to working race or started=false rejected", err)
	}
}
