// Command dpd is the DeployPanel control plane. Scaffold: it loads config,
// opens the database, applies migrations and serves the health and auth
// endpoints. See docs/ROADMAP.md for what v0.1 adds.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/hacrex/Deploy-Panel"
	"github.com/hacrex/Deploy-Panel/internal/agent"
	"github.com/hacrex/Deploy-Panel/internal/api"
	"github.com/hacrex/Deploy-Panel/internal/config"
	"github.com/hacrex/Deploy-Panel/internal/core/iam"
	"github.com/hacrex/Deploy-Panel/internal/core/site"
	"github.com/hacrex/Deploy-Panel/internal/deploy"
	"github.com/hacrex/Deploy-Panel/internal/logging"
	"github.com/hacrex/Deploy-Panel/internal/module"
	"github.com/hacrex/Deploy-Panel/internal/obs"
	"github.com/hacrex/Deploy-Panel/internal/outbox"
	"github.com/hacrex/Deploy-Panel/internal/secrets"
	"github.com/hacrex/Deploy-Panel/internal/store"
)

var version = "0.0.0-dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		runAdmin(os.Args[2:])
		return
	}

	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("dpd", version)
		return
	}

	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if err := cfg.CheckSecretKey(); err != nil {
		log.Fatalf("config: %v", err)
	}
	logger := logging.New(cfg.LogLevel)
	if cfg.SecretKeyFile == "" {
		logger.Warn("DP_SECRET_KEY_FILE is not set; secrets cannot be stored yet")
	}
	if !config.IsLoopbackAddr(cfg.Listen) {
		logger.Warn("listening on a non-loopback address (DP_ALLOW_PUBLIC_LISTEN is set)", "listen", cfg.Listen)
	}

	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o750); err != nil {
		log.Fatalf("database directory: %v", err)
	}
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	applied, err := store.Migrate(ctx, db)
	if err != nil {
		log.Fatalf("migrate: %v", err)
	}
	if len(applied) > 0 {
		log.Printf("applied migrations: %v", applied)
	}

	// Validate DP_MODULES against the modules compiled into this binary. No
	// modules ship yet, so any configured name is correctly reported as
	// unavailable instead of being silently ignored.
	registry := module.NewRegistry()
	enabledModules, err := registry.Order(cfg.Modules)
	if err != nil {
		log.Fatalf("modules: %v", err)
	}
	if len(enabledModules) > 0 {
		logger.Info("modules enabled", "count", len(enabledModules))
	}

	svc := iam.New(iam.NewDBStore(db), cfg.LoginMaxAttempts, cfg.LoginLockoutFor).
		WithSessionLifetime(cfg.SessionLifetime)

	if cfg.BootstrapEmail != "" {
		u, team, err := svc.Bootstrap(ctx, cfg.BootstrapTeam, cfg.BootstrapEmail, cfg.BootstrapPassword)
		switch {
		case errors.Is(err, iam.ErrAlreadyInitialized):
			log.Print("bootstrap: users already exist, skipping")
		case err != nil:
			log.Fatalf("bootstrap: %v", err)
		default:
			log.Printf("bootstrap: created owner %s in team %q (%s)", u.Email, team.Name, team.ID)
		}
	}

	siteSvc := site.NewService(site.NewDBStore(db))
	if cfg.SecretKeyFile != "" {
		secSvc, err := secrets.New(cfg.SecretKeyFile)
		if err != nil {
			log.Fatalf("secrets: %v", err)
		}
		siteSvc.WithSecrets(secSvc)
		logger.Info("secret encryption enabled")
	}

	// Deployment pipeline: outbox-backed job dispatcher sends site.apply jobs
	// to agents via the Connect stream.
	dispatcher := outbox.NewDispatcher(outbox.NewDBStore(db), agent.NewSigner())
	deploySvc := deploy.NewService(deploy.NewDBStore(db), dispatcher)
	siteSvc.WithDeploy(deploySvc)

	// Observability: log and stats storage/retrieval.
	obsSvc := obs.NewDBStore(db)
	apiSrv := api.New(svc, &cfg,
		api.WithVersion(version),
		api.WithDBPing(db.PingContext),
		api.WithSites(siteSvc),
		api.WithObs(obsSvc),
		api.WithLogger(logger),
	)

	mux := http.NewServeMux()
	mux.Handle("/", deploypanel.WebUIHandler(apiSrv.Handler()))

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	logger.Info("dpd listening", "version", version, "listen", cfg.Listen)

	// gRPC agent server: agents dial out over mTLS to enroll and receive jobs.
	// For MVP we use a self-signed server cert; agents connect with
	// InsecureSkipVerify (cert pinning lands post-v0.1).
	agentRegistry := agent.NewRegistry(agent.NewDBStore(db))
	agentSrv := agent.NewService(agentRegistry, obsSvc, db, agent.NewSigner())
	grpcSrv := grpc.NewServer(
		grpc.Creds(credentials.NewServerTLSFromCert(&tls.Certificate{
			Certificate: [][]byte{mustServerCert()},
		})),
	)
	agent.RegisterService(grpcSrv, agentSrv)

	agentLis, err := net.Listen("tcp", cfg.AgentListen)
	if err != nil {
		log.Fatalf("agent listener: %v", err)
	}
	go func() {
		<-ctx.Done()
		grpcSrv.Stop()
	}()
	go func() {
		logger.Info("dpd agent gRPC listening", "listen", cfg.AgentListen)
		if err := grpcSrv.Serve(agentLis); err != nil {
			log.Printf("agent gRPC server stopped: %v", err)
		}
	}()

	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// mustServerCert returns a self-signed TLS certificate for the agent gRPC
// listener. In production this is replaced with a proper CA-signed cert.
func mustServerCert() []byte {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("generate server key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "deploypanel-agent-grpc"},
		NotBefore:    time.Now().UTC(),
		NotAfter:     time.Now().UTC().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		log.Fatalf("create server cert: %v", err)
	}
	return der
}

// runAdmin implements `dpd admin create`: bootstrap the first owner without
// starting the HTTP server. It is the CLI counterpart of DP_BOOTSTRAP_*.
func runAdmin(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: dpd admin create --email you@example.com [--team Default] [--password ...]")
		os.Exit(2)
	}
	switch args[0] {
	case "create":
	default:
		fmt.Fprintf(os.Stderr, "unknown admin command %q\n", args[0])
		os.Exit(2)
	}

	fs := flag.NewFlagSet("admin create", flag.ExitOnError)
	email := fs.String("email", "", "owner email (required)")
	password := fs.String("password", "", "owner password (or DP_ADMIN_PASSWORD, or read from stdin)")
	teamName := fs.String("team", "", "team name (default: DP_BOOTSTRAP_TEAM or Default)")
	dbPath := fs.String("db", "", "database path (default: DP_DB_PATH)")
	_ = fs.Parse(args[1:])

	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if *dbPath != "" {
		cfg.DBPath = *dbPath
	}
	if *teamName != "" {
		cfg.BootstrapTeam = *teamName
	}
	if *email == "" {
		log.Fatal("admin create: --email is required")
	}

	pw := *password
	if pw == "" {
		pw = os.Getenv("DP_ADMIN_PASSWORD")
	}
	if pw == "" {
		fmt.Fprint(os.Stderr, "password: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			log.Fatalf("admin create: read password: %v", err)
		}
		pw = strings.TrimSpace(line)
	}

	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o750); err != nil {
		log.Fatalf("database directory: %v", err)
	}
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if _, err := store.Migrate(ctx, db); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	svc := iam.New(iam.NewDBStore(db), cfg.LoginMaxAttempts, cfg.LoginLockoutFor)
	u, team, err := svc.Bootstrap(ctx, cfg.BootstrapTeam, *email, pw)
	if err != nil {
		log.Fatalf("admin create: %v", err)
	}
	fmt.Printf("created owner %s in team %q (%s)\n", u.Email, team.Name, team.ID)
}
