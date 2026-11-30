package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nais/fasit/internal/fasitd/daemon"
	"github.com/nais/fasit/internal/fasitd/protogen"
	"github.com/nais/fasit/internal/helm"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"k8s.io/client-go/rest"
)

// sessionRotation keeps sessions well inside the projected token's lifetime:
// kubelet refreshes the 1h token at 80% of its age, so a freshly read token
// has at least ~12 minutes left, and Fasit allows a session 30 minutes past
// its token's expiry.
const sessionRotation = 20 * time.Minute

// Version is set at build time via ldflags.
var Version = "dev"

var cfg = DefaultConfig()

func init() {
	flag.StringVar(&cfg.BindAddress, "bind-address", cfg.BindAddress, "Bind address for metrics")
	flag.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "which log level to output")
	flag.StringVar(&cfg.FasitAddress, "fasit-address", cfg.FasitAddress, "Fasit fasitd gRPC address")
	flag.StringVar(&cfg.TenantName, "tenant-name", "test", "tenant name")
	flag.StringVar(&cfg.Env, "env", "dev", "cluster environment")
	flag.StringVar(&cfg.IAPAudience, "iap-audience", "", "IAP audience (OAuth client ID) for the ID token sent to Fasit")
	flag.BoolVar(&cfg.Insecure, "insecure", cfg.Insecure, "connect without TLS/IAP (local development)")
	flag.BoolVar(&cfg.Production, "production", false, "run in-cluster (real helm release inventory)")
	flag.BoolVar(&cfg.DryRun, "dry-run", cfg.DryRun, "acknowledge commands without executing Helm")
	flag.DurationVar(&cfg.TerminationGracePeriod, "termination-grace-period", cfg.TerminationGracePeriod, "pod termination grace period; caps self-upgrade timeouts (0 disables)")
}

func main() {
	flag.Parse()
	log := newLogger(cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log); err != nil {
		log.With("err", err).Error("fatal")
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	dialOpts, err := dialOptions()
	if err != nil {
		return err
	}

	conn, err := grpc.NewClient(cfg.FasitAddress, dialOpts...)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	client := protogen.NewFasitdClient(conn)

	instance, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("resolve hostname: %w", err)
	}

	opts := daemon.AgentOptions{
		Tenant:      cfg.TenantName,
		Environment: cfg.Env,
		Version:     Version,
		Instance:    instance,
		DryRun:      cfg.DryRun,

		TerminationGracePeriod: cfg.TerminationGracePeriod,
		SessionRotation:        sessionRotation,
	}

	if cfg.Production {
		kubeConfig, err := rest.InClusterConfig()
		if err != nil {
			return err
		}
		opts.ReleaseLister = helm.New(kubeConfig, "nais-system", log.With("subsystem", "helm"))
		opts.ReleaseInterval = 15 * time.Minute
		opts.Executor = daemon.NewHelmExecutor(kubeConfig, "nais-system", log)
	}

	agent := daemon.NewAgent(client, opts, log)

	go func() {
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.Handler())
		mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
			if !agent.Ready() {
				http.Error(w, "not registered", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		srv := &http.Server{Addr: cfg.BindAddress, Handler: mux, ReadHeaderTimeout: 2 * time.Second}
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.With("err", err).Error("metrics server")
		}
	}()

	for {
		err = agent.Run(ctx)
		if err == nil && ctx.Err() == nil {
			log.Info("fasitd session ended; reconnecting")
			continue
		}
		log.With("err", err).Warn("fasitd session ended")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}

func dialOptions() ([]grpc.DialOption, error) {
	keepaliveOpt := grpc.WithKeepaliveParams(keepalive.ClientParameters{
		Time:                30 * time.Second,
		Timeout:             10 * time.Second,
		PermitWithoutStream: true,
	})

	if cfg.Insecure {
		return []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials()), keepaliveOpt}, nil
	}

	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials.NewTLS(nil)),
		keepaliveOpt,
	}
	ksa, err := KSAPerRPCCredentials()
	if err != nil {
		return nil, err
	}
	opts = append(opts, grpc.WithPerRPCCredentials(ksa))
	return opts, nil
}

func newLogger(level string) *slog.Logger {
	lvl := new(slog.LevelVar)
	switch level {
	case "debug":
		lvl.Set(slog.LevelDebug)
	case "warn", "warning":
		lvl.Set(slog.LevelWarn)
	case "error":
		lvl.Set(slog.LevelError)
	default:
		lvl.Set(slog.LevelInfo)
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}
