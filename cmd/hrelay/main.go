package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/avery20024/herdr-async-message-relay/internal/deliver"
	"github.com/avery20024/herdr-async-message-relay/internal/i18n"
	"github.com/avery20024/herdr-async-message-relay/internal/queueui"
	"github.com/avery20024/herdr-async-message-relay/internal/roles"
	"github.com/avery20024/herdr-async-message-relay/internal/service"
	sqlcpkg "github.com/avery20024/herdr-async-message-relay/internal/sqlc"
)

// version 由發布建置的 ldflags 注入；開發時直接 go run 則顯示 dev。
var version = "dev"

func call(ctx context.Context, c deliver.Config, method, path string, input any) error {
	var data []byte
	var err error
	if input != nil {
		data, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket())
	}}}
	defer client.CloseIdleConnections()
	if c.IsCore() && path != "/v1/status" {
		// 即使 --ensure=false，也須先確認 listener 不是舊 Herdr 或另一個 core。
		req, err := http.NewRequestWithContext(ctx, "GET", "http://unix/v1/status", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("core relay binding probe returned HTTP %d", resp.StatusCode)
		}
		if err := c.ValidateStatusBinding(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://unix"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		// API 錯誤原文屬於協定證據，不依 CLI 語系改寫。
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if c.IsCore() && path == "/v1/status" {
		if err := c.ValidateStatusBinding(body); err != nil {
			return err
		}
	}
	_, err = os.Stdout.Write(body)
	return err
}

func newFlags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	// 先抑制標準套件自動輸出，選定語系後才顯示說明或回報錯誤。
	f.SetOutput(io.Discard)
	return f
}

func flagsResult(ctx context.Context, f *flag.FlagSet, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		language := i18n.FromContext(ctx)
		f.VisitAll(func(option *flag.Flag) { option.Usage = language.Text(option.Usage) })
		f.SetOutput(os.Stderr)
		fmt.Fprint(os.Stderr, language.Format("Usage of %s:\n", f.Name()))
		f.PrintDefaults()
	} else if err != nil {
		return i18n.Errorf("invalid command options: %w", err)
	}
	return err
}

func run(ctx context.Context, args []string) (err error) {
	global := newFlags("hrelay")
	root := global.String("root", os.Getenv("DELIVER_ROOT"), "relay root containing agent foreground directories")
	choice := global.String("lang", "", "display language: auto, en or zh-TW")
	parseErr := global.Parse(args)
	language, err := i18n.Resolve(*choice, os.Getenv)
	if err != nil {
		return err
	}
	ctx = i18n.WithLanguage(ctx, language)
	defer func() { err = i18n.LocalizeError(language, err) }()
	if errors.Is(parseErr, flag.ErrHelp) {
		if err := printHelp(os.Stderr, language); err != nil {
			return err
		}
	}
	if err := flagsResult(ctx, global, parseErr); err != nil {
		return err
	}
	if global.NArg() < 1 {
		return i18n.NewError("usage: hrelay [--lang auto|en|zh-TW] [--root PATH] help|version|init|ps|stop|start|rm|cli|server|service|serve|send|status|show|resolve|cancel")
	}
	if handled, helpErr := dispatchHelp(global.Args(), language); handled {
		return helpErr
	}
	if global.NArg() == 1 && global.Arg(0) == "version" {
		_, err := fmt.Fprintf(os.Stdout, "hrelay %s\n", version)
		return err
	}
	if global.Arg(0) == "cli" {
		return runCLIInstall(ctx, global.Args()[1:])
	}
	switch global.Arg(0) {
	case "ps", "stop", "start", "rm":
		return runInstances(ctx, global.Arg(0), global.Args()[1:])
	}
	if global.Arg(0) == "init" {
		return runInit(global.Args()[1:])
	}
	if global.Arg(0) == "server" {
		return runServer(ctx, *root, global.Args()[1:])
	}
	if global.Arg(0) == "service" {
		return runService(ctx, *root, global.Args()[1:])
	}
	if global.Arg(0) == "claude-run" {
		return runClaude(ctx, *root, global.Args()[1:])
	}
	if global.Arg(0) == "claude-hook" {
		if err := runClaudeGuard(ctx, *root, global.Args()[1:], true); err != nil {
			return claudeHookError{err}
		}
		return nil
	}
	if global.Arg(0) == "claude-guard" {
		return runClaudeGuard(ctx, *root, global.Args()[1:], false)
	}
	c, err := deliver.LoadConfig(*root)
	if err != nil {
		return err
	}
	command, rest := global.Arg(0), global.Args()[1:]
	f := newFlags(command)
	switch command {
	case "ui":
		if len(rest) != 0 {
			return i18n.NewError("ui takes no arguments")
		}
		return queueui.Run(ctx, c, language)
	case "serve":
		if len(rest) != 0 {
			return i18n.NewError("serve takes no arguments")
		}
		serveCtx := ctx
		socket := os.Getenv("HERDR_SOCKET_PATH")
		if c.IsCore() {
			socket = c.CoreSocket
		}
		if os.Getenv(deliver.ExitWhenHerdrGoneEnv) == "1" && filepath.IsAbs(socket) {
			var stop context.CancelFunc
			serveCtx, stop = context.WithCancel(ctx)
			defer stop()
			go deliver.WatchHerdr(serveCtx, socket, 5*time.Second, 6, func() {
				slog.Default().Info("backend socket is gone; stopping relay", "backend", c.BackendName(), "socket", socket)
				stop()
			})
		}
		return deliver.Serve(serveCtx, c, slog.Default())
	case "send":
		from := f.String("from", "", "sender hint; verified against caller pwd and live seat")
		to := f.String("to", "", "recipient role")
		body := f.String("body", "", "exact message body")
		key := f.String("key", "", "idempotency key; reuse for network retries")
		ensure := f.Bool("ensure", false, "ensure a supervised relay is ready before enqueue")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		specified := make(map[string]bool)
		f.Visit(func(option *flag.Flag) { specified[option.Name] = true })
		short := f.NArg() != 0
		if short {
			if f.NArg() != 2 || specified["to"] || specified["body"] {
				return i18n.NewError("usage: hrelay send [--from ROLE] [--key KEY] ROLE MESSAGE; do not mix positional and --to/--body forms")
			}
			*to, *body = f.Arg(0), f.Arg(1)
			if !specified["ensure"] {
				*ensure = true
			}
		}
		if *key == "" {
			*key = deliver.NewID("key-")
		}
		request := deliver.SendRequest{Sender: *from, Recipient: *to, Body: *body, Key: *key}
		// 先檢查本文／地址，避免無效請求觸發席位查詢或服務註冊。
		if request.Sender == "" {
			request.Sender = "sender"
		}
		if err := c.Validate(request); err != nil {
			return err
		}
		cwd, err := os.Getwd()
		if err != nil {
			return i18n.Errorf("cannot determine sender pwd: %w", err)
		}
		caller := deliver.SenderContext{
			CWD: cwd, Explicit: *from, Environment: os.Getenv("HERDR_RELAY_FROM"),
			Legacy: os.Getenv("HERDR_SEND_FROM"), Pane: os.Getenv("HERDR_PANE_ID"),
			Tab: os.Getenv("HERDR_TAB_ID"), InsideHerdr: os.Getenv("HERDR_ENV") != "",
		}
		if c.IsCore() {
			// backend 已驗證 HC socket／本機 ID；不混入繼承的舊 Herdr pane／tab。
			caller.Pane, caller.Tab, caller.InsideHerdr = os.Getenv("HC_TERMINAL_ID"), "", false
		}
		request.Sender, err = deliver.IdentifySender(ctx, c, caller, c.DeliveryBackend())
		if err != nil {
			return err
		}
		if *ensure {
			manager, err := service.New()
			if err != nil {
				return err
			}
			if err := manager.Ensure(ctx, c, false); err != nil {
				return i18n.Errorf("relay startup failed; no message was enqueued: %w", err)
			}
		}
		err = call(ctx, c, "POST", "/v1/messages", request)
		if err != nil {
			return i18n.Errorf("send not confirmed; it may already be stored. Inspect status or retry identical content with --key %q: %w", *key, err)
		}
		return nil
	case "status":
		if len(rest) != 0 {
			return i18n.NewError("status takes no arguments")
		}
		return call(ctx, c, "GET", "/v1/status", nil)
	case "show":
		if len(rest) != 1 || strings.ContainsAny(rest[0], "/?#") {
			return i18n.NewError("show requires message or batch ID")
		}
		if strings.HasPrefix(rest[0], "batch-") {
			return call(ctx, c, "GET", "/v1/batches/"+rest[0], nil)
		}
		if !strings.HasPrefix(rest[0], "msg-") {
			return i18n.NewError("show requires message or batch ID")
		}
		return call(ctx, c, "GET", "/v1/messages/"+rest[0], nil)
	case "resolve":
		id := f.String("batch", "", "uncertain batch ID")
		action := f.String("action", "", "retry or submitted")
		note := f.String("note", "", "inspection evidence")
		confirm := f.Bool("confirm", false, "explicitly confirm inspection and resolution")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		if f.NArg() != 0 || !strings.HasPrefix(*id, "batch-") || strings.ContainsAny(*id, "/?#") {
			return i18n.NewError("resolve requires --batch batch-ID")
		}
		return call(ctx, c, "POST", "/v1/batches/"+*id+"/resolve", map[string]any{"action": *action, "note": *note, "confirm": *confirm})
	case "cancel":
		msgID := f.String("msg", "", "queued message ID")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		if f.NArg() != 0 || !strings.HasPrefix(*msgID, "msg-") || strings.ContainsAny(*msgID, "/?#") {
			return i18n.NewError("cancel requires --msg msg-ID")
		}
		return call(ctx, c, "POST", "/v1/messages/"+*msgID+"/cancel", nil)
	case "pull":
		roleFlag := f.String("role", "", "recipient role to pull for (default: derived from current directory)")
		limitFlag := f.Int64("limit", 50, "max messages to pull at once")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		recipient := *roleFlag
		if recipient == "" {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			recipient, err = deliver.RoleFromDirectory(c.Root, cwd)
			if err != nil {
				return i18n.Errorf("cannot derive role from current directory: %w", err)
			}
		}
		if !roles.ValidName(recipient) {
			return i18n.NewError("pull requires a valid role name")
		}
		store, err := deliver.OpenStore(ctx, c.DBPath())
		if err != nil {
			return err
		}
		defer store.DB.Close()
		msgs, err := store.Pull(ctx, recipient, *limitFlag)
		if err != nil {
			return err
		}
		if len(msgs) == 0 {
			fmt.Println("no queued messages")
			return nil
		}
		fmt.Print(deliver.RenderPull(recipient, msgs))
		return nil
	case "cancel-uncertain":
		batchID := f.String("batch", "", "uncertain batch ID")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		if f.NArg() != 0 || !strings.HasPrefix(*batchID, "batch-") || strings.ContainsAny(*batchID, "/?#") {
			return i18n.NewError("cancel-uncertain requires --batch batch-ID")
		}
		store, err := deliver.OpenStore(ctx, c.DBPath())
		if err != nil {
			return err
		}
		defer store.DB.Close()
		return store.CancelUncertainBatch(ctx, *batchID)
	case "resend":
		batchID := f.String("batch", "", "uncertain batch ID")
		if err := flagsResult(ctx, f, f.Parse(rest)); err != nil {
			return err
		}
		if f.NArg() != 0 || !strings.HasPrefix(*batchID, "batch-") || strings.ContainsAny(*batchID, "/?#") {
			return i18n.NewError("resend requires --batch batch-ID")
		}
		if !c.IsCore() {
			return i18n.NewError("resend requires core backend (HC_SOCKET must be set)")
		}
		store, err := deliver.OpenStore(ctx, c.DBPath())
		if err != nil {
			return err
		}
		defer store.DB.Close()
		batch, err := store.GetUncertainBatch(ctx, *batchID)
		if err != nil {
			return err
		}
		msgs := make([]sqlcpkg.Message, len(batch.Messages))
		for i, row := range batch.Messages {
			msgs[i] = sqlcpkg.Message{ID: row.ID, Sender: row.Sender, Recipient: row.Recipient, Body: row.Body, State: row.State, Seq: row.Seq}
		}
		body := deliver.RenderBatch(*batchID, msgs)
		core := deliver.CLICore{Binary: c.Core, Socket: c.CoreSocket, Root: c.Root, Timeout: c.CommandTimeout}
		if err := core.SendDirect(ctx, batch.Messages[0].Recipient, batch.Pane, body); err != nil {
			return err
		}
		return store.MarkBatchDirectSent(ctx, *batchID)
	default:
		return i18n.Errorf("unknown command %q", command)
	}
}

func main() {
	// 此工具只支援 macOS／Linux；新建 DB、WAL、socket 與鎖皆使用私人權限。
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "hrelay:", err)
		var hookErr claudeHookError
		if errors.As(err, &hookErr) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

// runInit 在指定目錄（預設當前目錄）建立根目錄標記檔，不載入設定也不碰佇列或服務。
func runInit(args []string) error {
	if len(args) > 1 {
		return i18n.NewError("usage: hrelay init [PATH]")
	}
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	root, created, err := deliver.InitRoot(dir)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(os.Stdout, "created %s\n", filepath.Join(root, deliver.RootMarker))
	} else {
		fmt.Fprintf(os.Stdout, "already initialized: %s\n", filepath.Join(root, deliver.RootMarker))
	}
	fmt.Fprintf(os.Stdout, "export DELIVER_ROOT=%q\nexport HERDR_RELAY_FROM=ROLE\n", root)
	return nil
}
