package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avery20024/herdr-async-message-relay/internal/deliver"
	"github.com/avery20024/herdr-async-message-relay/internal/sqlc"
)

func TestResendCLIUsesShortAddressAndPreservesBatch(t *testing.T) {
	for _, mode := range []string{"success", "missing-terminal", "generation-changed", "role-changed", "send-fails", "bad-confirmation"} {
		t.Run(mode, func(t *testing.T) {
			legacy := cliConfig(t)
			dir := t.TempDir()
			// socket 位於測試自建短目錄；不使用席位繼承的 socket／state。
			socket := filepath.Join(legacy.StateDir, "fake-core.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					_ = conn.Close()
				}
			}()
			t.Cleanup(func() { _ = listener.Close(); <-done })
			t.Setenv("HRELAY_BACKEND", "core")
			t.Setenv("HC_TERMINAL_ID", "")
			t.Setenv("HC_TERMINAL_SOCKET", "")
			t.Setenv("HC_SOCKET", socket)
			t.Setenv("HC_BIN_PATH", filepath.Join(dir, "hc"))
			c, err := deliver.LoadConfig(legacy.Root)
			if err != nil {
				t.Fatal(err)
			}
			binding, _ := json.Marshal(map[string]any{"schema": 1, "project_root": c.Root, "backend": "core", "core_socket": socket})
			if err := os.WriteFile(filepath.Join(c.StateDir, "backend.json"), binding, 0600); err != nil {
				t.Fatal(err)
			}
			cwd := filepath.Join(c.Root, "roles", "inbox")
			if err := os.MkdirAll(cwd, 0700); err != nil {
				t.Fatal(err)
			}
			terminal := map[string]any{"address": "t70", "name": "gm", "state": "live", "cwd": cwd,
				"foreground": map[string]any{"cwd": cwd, "pid": 29611}, "status": map[string]any{"app": "claude-code", "state": "done"},
				"turn": 1056, "created_ms": 1795483914679, "pid": 29611}
			if mode == "generation-changed" {
				terminal["pid"] = 29612
			}
			if mode == "role-changed" {
				terminal["name"] = "reviewer"
			}
			encoded, _ := json.Marshal(terminal)
			if err := os.WriteFile(filepath.Join(dir, "get.json"), encoded, 0600); err != nil {
				t.Fatal(err)
			}
			ls := `{"terminals":[{"address":"t70","state":"live"}]}`
			if mode == "missing-terminal" {
				ls = `{"terminals":[]}`
			}
			response := `{"turn":1056,"status":"working","started":true}`
			if mode == "bad-confirmation" {
				response = `{}`
			}
			sendExit := ""
			if mode == "send-fails" {
				sendExit = "exit 3; "
			}
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
			callsPath := filepath.Join(dir, "calls")
			script := "#!/bin/sh\nset -eu\nprintf '%s\\000' \"$@\" >> " + quote(callsPath) + "\ncase \"$1\" in\n" +
				"ls) printf '%s' " + quote(ls) + ";;\n" +
				"get) [ \"$4\" = t70 ]; cat " + quote(filepath.Join(dir, "get.json")) + ";;\n" +
				"send) [ \"$4\" = t70 ]; " + sendExit + "printf '%s' " + quote(response) + ";;\n*) exit 99;;\nesac\n"
			if err := os.WriteFile(c.Core, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			store, err := deliver.OpenStore(ctx, c.DBPath())
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			body := "exact\n'quoted' $(never)\n"
			msg, err := store.Enqueue(ctx, deliver.SendRequest{Sender: "director", Recipient: "gm", Body: body, Key: "test-resend"})
			if err != nil {
				t.Fatal(err)
			}
			batchID := "batch-test-resend"
			if err := store.Claim(ctx, sqlc.Batch{ID: batchID, Recipient: "gm", Pane: "t70@1795483914679:29611:29611", BaselineSeq: 1000, CreatedAt: 1}, []sqlc.Message{msg}); err != nil {
				t.Fatal(err)
			}
			if err := store.Finish(ctx, batchID, "uncertain", "test only"); err != nil {
				t.Fatal(err)
			}
			if err := run(ctx, []string{"--root", c.Root, "resend", "--batch", batchID}); (err == nil) != (mode == "success") {
				t.Fatalf("mode %s: %v", mode, err)
			}
			after, err := store.Q.GetMessage(ctx, msg.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantState := "uncertain"
			if mode == "success" {
				wantState = "submitted"
			}
			if after.ID != msg.ID || after.Body != body || after.IdempotencyKey != msg.IdempotencyKey || after.Seq != msg.Seq || after.State != wantState || after.BatchID.String != batchID {
				t.Fatalf("message unexpectedly changed: %+v", after)
			}
			calls, err := os.ReadFile(callsPath)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if !strings.Contains(string(calls), "send\x00--json\x00--\x00t70\x00") || !strings.Contains(string(calls), body) || !strings.Contains(string(calls), msg.ID) || strings.Contains(string(calls), "t70@") {
					t.Fatalf("wrong hc arguments: %q", calls)
				}
				batch, err := store.Q.LatestBatch(ctx, "gm")
				if err != nil || batch.State != "resolved_submitted" {
					t.Fatal(batch, err)
				}
				// 成功的批次不可再次重送。
				if err := run(ctx, []string{"--root", c.Root, "resend", "--batch", batchID}); err == nil {
					t.Fatal("submitted batch resent")
				}
			} else if mode != "send-fails" && mode != "bad-confirmation" && strings.Contains(string(calls), "send\x00") {
				t.Fatal("identity failure invoked send")
			}
		})
	}
}
