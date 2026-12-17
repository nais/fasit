package fasit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"cloud.google.com/go/pubsub/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/nais/fasit/internal/contextloader"
	"github.com/nais/fasit/internal/database"
	"github.com/nais/fasit/internal/environmentmanagement"
	"github.com/nais/fasit/internal/fakeagent"
	"github.com/nais/fasit/internal/fasitd"
	"github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/helm"
	"github.com/nais/fasit/internal/ioconvenience"
	"github.com/nais/fasit/internal/message"
	"github.com/nais/fasit/internal/reconciler"
	"github.com/nais/fasit/internal/slack"
	"github.com/sethvargo/go-envconfig"
	"go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	metricsdk "go.opentelemetry.io/otel/sdk/metric"
	"golang.org/x/sync/errgroup"

	// Supported database drivers.
	_ "github.com/GoogleCloudPlatform/cloudsql-proxy/proxy/dialers/postgres"
	_ "github.com/lib/pq"

	// Automatically set GOMAXPROCS to number of available CPUs. Might improve
	// performance in a containerized environment.
	_ "go.uber.org/automaxprocs"
)

// Version is set at build time via ldflags.
var Version = "dev"

func Run(ctx context.Context) error {
	if err := loadEnvFile(); err != nil {
		return fmt.Errorf("error loading .env file: %w", err)
	}

	cfg, err := newConfig(ctx, envconfig.OsLookuper())
	if err != nil {
		return fmt.Errorf("error loading config: %w", err)
	}

	log := newLogger(cfg.LogLevel)

	meter, err := newMetricsProvider()
	if err != nil {
		return fmt.Errorf("error creating metrics provider: %w", err)
	}

	slackClient := slack.New(cfg.SlackAPIToken)

	log.Info("starting database client")

	queryTracer, err := database.NewQueryMetricsTracer(meter)
	if err != nil {
		return fmt.Errorf("error creating query metrics tracer: %w", err)
	}

	pool, closers, err := database.NewConnPool(ctx, cfg.DBConnectionDSN, log, database.WithQueryTracer(queryTracer))
	if err != nil {
		return fmt.Errorf("error setting up database: %w", err)
	}
	defer ioconvenience.CloseWithLog(closers, log)

	if err := database.RegisterPoolMetrics(meter, pool); err != nil {
		return fmt.Errorf("error registering pool metrics: %w", err)
	}

	feature.InitializeTemplateVars(cfg.IAPAudience)

	loadContext, err := contextloader.NewLoaderFunc(pool, log)
	if err != nil {
		return fmt.Errorf("creating setup context: %w", err)
	}

	ctx = loadContext(ctx)

	rec, err := reconciler.New(pool, meter, log.With("component", "reconciler"))
	if err != nil {
		return fmt.Errorf("creating reconciler: %w", err)
	}
	ctx = reconciler.WithContext(ctx, rec)

	go rec.TimeoutPendingDeploys(ctx, log)

	if cfg.AssignmentExpiryInterval > 0 {
		go featureassignment.RunExpiry(ctx, log.With("component", "assignment-expiry"), cfg.AssignmentExpiryInterval, reconciler.TriggerReconcile)
	}

	var (
		newPublisher   reconciler.NewPublisher
		receiverClient reconciler.ReceiverClient
		fakeAgent      *fakeagent.Agent
	)
	if cfg.LocalFakeNaisd {
		log.Warn("FASIT_FAKE_NAISD enabled: using in-process fake naisd, no Pub/Sub")
		helm.ListChartVersions = feature.ListVersionsForChart
		fakeAgent = fakeagent.New(log.With("component", "fake-naisd"), fakeagent.Options{
			FailingEnvs:    cfg.FakeNaisdFailingEnvs,
			UnhealthyEnvs:  cfg.FakeNaisdUnhealthyEnvs,
			OrphanReleases: cfg.FakeNaisdOrphanReleases,
		})
		newPublisher = fakeAgent.Publisher
		receiverClient = fakeAgent
	} else {
		log.Info("starting pub/sub client")
		pubSubClient, err := pubsub.NewClient(ctx, cfg.GCPProjectID)
		if err != nil {
			return fmt.Errorf("error creating pub/sub client: %w", err)
		}
		defer ioconvenience.CloseWithLog(pubSubClient, log)
		log.Info("successfully started pub/sub client")

		newPublisher = func(topicID string, log *slog.Logger) reconciler.Publisher {
			p := message.NewPublisher[message.DeployInstruction](pubSubClient, cfg.GCPProjectID, topicID, log)
			p.SetMeter(meter)
			return p
		}
		receiverClient = message.NewSubscriber[message.Status](pubSubClient, cfg.GCPProjectID, cfg.StatusSubscriptionID, log)
	}

	deployer, err := reconciler.NewPubSubDeployer(pool, newPublisher, meter, log)
	if err != nil {
		return err
	}

	if err := fasitd.CheckListenerSecurity(cfg.FasitdGRPCBindAddress, cfg.InsecureSkipProxy); err != nil {
		return err
	}
	fasitdServer, err := fasitd.NewServer(pool, loadContext, meter, log)
	if err != nil {
		return fmt.Errorf("creating fasitd server: %w", err)
	}
	fasitdDeployer, err := fasitd.NewDeployer(pool, fasitdServer, loadContext, meter, log)
	if err != nil {
		return fmt.Errorf("creating fasitd deployer: %w", err)
	}

	go func() {
		if err := runFasitdGRPC(ctx, fasitdServer, loadContext, cfg, log); err != nil {
			log.With("err", err).Error("running fasitd GRPC server")
		}
	}()

	// naisd over Pub/Sub stays canonical; fasitd shadows the same decisions.
	deployers := reconciler.NewMultiDeployer(deployer, log, fasitdDeployer)
	rec.SetDeployer(deployers)

	reconcileInterval := 1 * time.Minute
	if cfg.LocalFakeNaisd {
		reconcileInterval = 5 * time.Second
	}
	go rec.Run(ctx, reconcileInterval, deployers)

	if fakeAgent != nil {
		go fakeAgent.ReportHealth(ctx, 30*time.Second)
	}

	receiver := reconciler.NewReceiver(
		pool,
		receiverClient,
		log,
		slackClient,
		cfg.SlackChannelFeatureAlerts,
		meter,
		cfg.slackUsers,
	)
	go receiver.Run(ctx)

	go func() {
		if err := runGRPC(ctx, pool, loadContext, cfg.GRPCBindAddress, log); err != nil {
			log.With("err", err).Error("running GRPC server")
		}
	}()

	serverCtx, serverCancel := context.WithCancel(ctx)
	defer serverCancel()

	httpServer, err := newHTTPServer(serverCtx, loadContext, cfg, meter, fasitdServer)
	if err != nil {
		return fmt.Errorf("error creating http server: %w", err)
	}

	apiHTTPServer, err := newAPIHTTPServer(serverCtx, loadContext, pool, cfg, log)
	if err != nil {
		return fmt.Errorf("error creating api http server: %w", err)
	}

	go func() {
		log.With("addr", "http://"+cfg.HTTPBindAddress+"/").Info("listening")
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.With("err", err).Error("running server")
		}
	}()

	go func() {
		log.With("addr", "http://"+cfg.APIHTTPBindAddress+"/api/v1").Info("api listening")
		if err := apiHTTPServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.With("err", err).Error("running api server")
		}
	}()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer cancel()
	<-ctx.Done()
	serverCancel()
	log.Info("Shutting down")

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var shutdownWG sync.WaitGroup
	shutdownWG.Add(2)
	go func() {
		defer shutdownWG.Done()
		if err := httpServer.Shutdown(timeoutCtx); err != nil {
			log.With("err", err).Error("shutting down server")
		}
	}()
	go func() {
		defer shutdownWG.Done()
		if err := apiHTTPServer.Shutdown(timeoutCtx); err != nil {
			log.With("err", err).Error("shutting down api server")
		}
	}()
	shutdownWG.Wait()

	return nil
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

func runGRPC(ctx context.Context, pool *pgxpool.Pool, loadContext contextloader.LoaderFunc, bindAddress string, log *slog.Logger) error {
	log.With("addr", bindAddress).Info("GRPC serving")
	lis, err := net.Listen("tcp", bindAddress)
	if err != nil {
		return fmt.Errorf("failed to listen: %w", err)
	}

	s := environmentmanagement.NewGrpcServer(pool, loadContext, log)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.Serve(lis) })
	g.Go(func() error {
		<-ctx.Done()
		s.GracefulStop()
		return nil
	})

	return g.Wait()
}

func runFasitdGRPC(ctx context.Context, srv *fasitd.Server, loadContext contextloader.LoaderFunc, cfg *Config, log *slog.Logger) error {
	s, err := fasitd.NewGrpcServer(srv, loadContext, cfg.IAPAudience, cfg.InsecureSkipProxy)
	if err != nil {
		return fmt.Errorf("creating fasitd grpc server: %w", err)
	}

	log.With("addr", cfg.FasitdGRPCBindAddress).Info("fasitd GRPC serving")
	lis, err := net.Listen("tcp", cfg.FasitdGRPCBindAddress)
	if err != nil {
		return fmt.Errorf("failed to listen: %w", err)
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.Serve(lis) })
	g.Go(func() error {
		<-ctx.Done()
		s.GracefulStop()
		return nil
	})

	return g.Wait()
}

func newMetricsProvider() (metric.Meter, error) {
	exporter, err := prometheus.New()
	if err != nil {
		return nil, err
	}

	prefixView := func(i metricsdk.Instrument) (metricsdk.Stream, bool) {
		s := metricsdk.Stream{Name: "fasit_" + i.Name}
		return s, true
	}

	return metricsdk.
		NewMeterProvider(
			metricsdk.WithReader(exporter),
			metricsdk.WithView(prefixView),
		).
		Meter("github.com/nais/fasit"), nil
}

// loadEnvFile will load a .env file if it exists. This is useful for local development.
func loadEnvFile() error {
	if _, err := os.Stat(".env"); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err := godotenv.Load(".env"); err != nil {
		return err
	}

	return nil
}
