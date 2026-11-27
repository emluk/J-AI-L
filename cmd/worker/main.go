// Command aw-worker is the restricted Agent Workspace worker.
//
//	aw-worker serve        run the worker daemon on a Unix socket (user service)
//	aw-worker stdio        serve one connection on stdin/stdout
//	aw-worker dial-stdio   bridge stdin/stdout to a running daemon (used over SSH)
//	aw-worker validate     print security validation results
//	aw-worker netpolicy    print nftables rules that enforce network policy for the worker uid
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"agentws/internal/docker"
	"agentws/internal/security"
	"agentws/internal/worker"
	"agentws/pkg/protocol"
	"agentws/pkg/redact"
)

func defaultSocket() string {
	if s := os.Getenv("AW_WORKER_SOCKET"); s != "" {
		return s
	}
	if _, err := os.Stat("/run/agent-workspace"); err == nil {
		return "/run/agent-workspace/worker.sock"
	}
	if rd := os.Getenv("XDG_RUNTIME_DIR"); rd != "" {
		return filepath.Join(rd, "agentws", "worker.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("agentws-%d", os.Getuid()), "worker.sock")
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "serve", "stdio", "validate":
		run(cmd, args)
	case "dial-stdio":
		fs := flag.NewFlagSet(cmd, flag.ExitOnError)
		sock := fs.String("socket", defaultSocket(), "worker socket")
		fs.Parse(args)
		dialStdio(*sock)
	case "netpolicy":
		netpolicy(args)
	case "call":
		call(args)
	case "template":
		template(args)
	case "version":
		fmt.Println(worker.Version)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: aw-worker serve|stdio|dial-stdio|validate|netpolicy|version [flags]")
	os.Exit(2)
}

func run(cmd string, args []string) {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	cfg := worker.Config{}
	fs.StringVar(&cfg.Socket, "socket", defaultSocket(), "Unix socket to listen on")
	fs.StringVar(&cfg.SocketGroup, "socket-group", os.Getenv("AW_SOCKET_GROUP"), "group allowed to connect (socket mode 0660)")
	uids := fs.String("allow-uid", os.Getenv("AW_ALLOW_UIDS"), "comma-separated additional UIDs allowed to connect")
	fs.StringVar(&cfg.Root, "root", envOr("AW_ROOT", filepath.Join(home, "workspaces")), "shared workspace root (e.g. /srv/ai-workspace)")
	fs.StringVar(&cfg.SharedAuthVolume, "shared-auth-volume", os.Getenv("AW_SHARED_AUTH_VOLUME"), "volume for shared auth profiles (e.g. claude-home of an existing launcher)")
	fs.StringVar(&cfg.AuthVolumeLayout, "auth-volume-layout", envOr("AW_AUTH_VOLUME_LAYOUT", "config"), "config: volume is CLAUDE_CONFIG_DIR; home: volume is the agent home")
	fs.StringVar(&cfg.State, "state", envOr("AW_STATE", filepath.Join(home, ".local", "state", "agentws")), "worker state directory")
	fs.StringVar(&cfg.DockerSocket, "docker-socket", docker.DefaultSocket(), "rootless Docker socket")
	mode := fs.String("socket-mode", envOr("AW_SOCKET_MODE", "0600"), "socket permissions (0660 when access is granted by ACL)")
	fs.BoolVar(&cfg.AllowRootful, "allow-rootful-docker", false, "DANGEROUS: accept a rootful Docker daemon (development only)")
	logFile := fs.String("log", "", "log file (default stderr; never stdout in stdio mode)")
	debug := fs.Bool("debug", false, "debug logging")
	fs.Parse(args)
	if m, err := strconv.ParseUint(*mode, 8, 32); err == nil && (m == 0o600 || m == 0o660) {
		cfg.SocketMode = os.FileMode(m)
	} else {
		fatal(fmt.Errorf("socket mode must be 0600 or 0660"))
	}
	for _, u := range strings.Split(*uids, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(u)); err == nil {
			cfg.AllowedUIDs = append(cfg.AllowedUIDs, n)
		}
	}
	var out io.Writer = os.Stderr
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fatal(err)
		}
		out = f
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(redact.NewHandler(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: lvl}))).With("component", "worker")

	w, err := worker.New(cfg, log)
	if err != nil {
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "serve":
		if err := w.ListenAndServe(ctx); err != nil {
			fatal(err)
		}
	case "stdio":
		w.Run(ctx)
		w.ServeConn(ctx, protocol.NewConnSplit(os.Stdin, os.Stdout, os.Stdin))
	case "validate":
		res := w.Validator.Validate(ctx)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(res)
		for _, c := range res.Checks {
			if c.Status == "fail" {
				os.Exit(1)
			}
		}
	}
}

// dialStdio bridges stdin/stdout to the local worker daemon so that SSH
// connections reach the long-lived daemon (sessions survive reconnects).
func dialStdio(sock string) {
	c, err := net.Dial("unix", sock)
	if err != nil {
		fatal(fmt.Errorf("worker daemon not reachable at %s: %w", sock, err))
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(c, os.Stdin); c.(*net.UnixConn).CloseWrite(); done <- struct{}{} }()
	go func() { io.Copy(os.Stdout, c); done <- struct{}{} }()
	<-done
}

// call performs one RPC against the running daemon and prints the result
// (diagnostics and provisioning validation).
func call(args []string) {
	fs := flag.NewFlagSet("call", flag.ExitOnError)
	sock := fs.String("socket", defaultSocket(), "worker socket")
	fs.Parse(args)
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fatal(fmt.Errorf("usage: aw-worker call [--socket PATH] METHOD [JSON-PARAMS]"))
	}
	c, err := net.Dial("unix", *sock)
	if err != nil {
		fatal(err)
	}
	conn := protocol.NewConn(c)
	defer conn.Close()
	var params json.RawMessage
	if fs.NArg() == 2 {
		params = json.RawMessage(fs.Arg(1))
	}
	if err := conn.Write(&protocol.Frame{T: protocol.FrameRequest, V: protocol.Version, ID: 1, Method: fs.Arg(0), Params: params}); err != nil {
		fatal(err)
	}
	for {
		f, err := conn.Read()
		if err != nil {
			fatal(err)
		}
		if f.T != protocol.FrameResponse || f.ID != 1 {
			continue
		}
		if f.Error != nil {
			fatal(f.Error)
		}
		os.Stdout.Write(append(f.Result, '\n'))
		return
	}
}

// template builds a template image with the worker's own logic (used by the
// provisioner to build the pinned agent image).
func template(args []string) {
	if len(args) != 2 || args[0] != "build" {
		fatal(fmt.Errorf("usage: aw-worker template build NAME"))
	}
	home, _ := os.UserHomeDir()
	cfg := worker.Config{}
	cfg.Root = envOr("AW_ROOT", filepath.Join(home, "workspaces"))
	cfg.State = filepath.Join(home, ".local", "state", "agentws-build")
	cfg.DockerSocket = docker.DefaultSocket()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	w, err := worker.New(cfg, log)
	if err != nil {
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := w.Workspaces.RequireDocker(ctx); err != nil {
		fatal(err)
	}
	if err := w.Workspaces.BuildTemplate(ctx, args[1], false); err != nil {
		fatal(err)
	}
}

func netpolicy(args []string) {
	fs := flag.NewFlagSet("netpolicy", flag.ExitOnError)
	uid := fs.Int("uid", os.Getuid(), "worker uid whose traffic is filtered")
	lan := fs.Bool("allow-lan", false, "allow private/LAN destinations")
	internet := fs.Bool("allow-internet", true, "allow public internet destinations")
	allow := fs.String("allow", "", "comma-separated IPs/CIDRs always allowed (e.g. resolved API endpoints)")
	fs.Parse(args)
	fmt.Print(security.NFTablesRules(*uid, *lan, *internet, strings.Split(*allow, ",")))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "aw-worker:", err)
	os.Exit(1)
}
