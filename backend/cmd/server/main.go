package main

//go:generate go run github.com/google/wire/cmd/wire

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/atrestmigrate"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/setup"
	"github.com/Wei-Shaw/sub2api/internal/web"

	"github.com/gin-gonic/gin"
)

//go:embed VERSION
var embeddedVersion string

// Build-time variables (can be set by ldflags)
var (
	Version   = ""
	Commit    = "unknown"
	Date      = "unknown"
	BuildType = "source" // "source" for manual builds, "release" for CI builds (set by ldflags)
)

func toStartupString(v any) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(fmtStartup(v), "\n", " "), "\r", " "))
}

func fmtStartup(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case error:
		return t.Error()
	default:
		return "non-string panic"
	}
}

func startOptionalBackgroundServices(startPluginManager, startPromptAudit func(context.Context) error) {
	if service.BackgroundJobsDisabled() {
		return
	}
	if startPluginManager != nil {
		if err := startPluginManager(context.Background()); err != nil {
			log.Printf("Plugin manager started in degraded state: %v", err)
		}
	}
	if startPromptAudit != nil {
		if err := startPromptAudit(context.Background()); err != nil {
			// Keep request serving available; persisted blocking intent still fails closed.
			log.Printf("Prompt Audit started in degraded state: %v", err)
		}
	}
}

func init() {
	// 如果 Version 已通过 ldflags 注入（例如 -X main.Version=...），则不要覆盖。
	if strings.TrimSpace(Version) != "" {
		return
	}

	// 默认从 embedded VERSION 文件读取版本号（编译期打包进二进制）。
	Version = strings.TrimSpace(embeddedVersion)
	if Version == "" {
		Version = "0.0.0-dev"
	}
}

// initLogger configures the default slog handler based on gin.Mode().
// In non-release mode, Debug level logs are enabled.
func main() {
	logger.InitBootstrap()
	defer logger.Sync()

	// at-rest 加密写入由 SUB2API_ATREST_ENABLED 控制，默认 false（关闭）：
	// 只有显式设为 "true" 且 SUB2API_ATREST_KEY 有效时才允许写密文。
	// 读取路径与开关无关：历史 enc:v2: 密文在加载到有效密钥时仍能解密，
	// 没有密钥时 fail-closed（绝不把密文当业务值返回）。
	// 开启前必须先跑真实网关请求验收（2026-11-22 上游 api_key 读不到导致全站 502）。
	if _, err := atrest.ConfigureFromEnv(); err != nil {
		log.Fatalf("Invalid at-rest configuration (check %s / %s): %v", atrest.EnabledEnv, atrest.KeyEnv, err)
	}

	// Parse command line flags
	setupMode := flag.Bool("setup", false, "Run setup wizard in CLI mode")
	showVersion := flag.Bool("version", false, "Show version information")
	migrateOnly := flag.Bool("migrate-only", false, "Apply database migrations and exit")
	checkMigrations := flag.Bool("check-migrations", false, "Validate database migrations without changing schema and exit")
	atRestMigrate := flag.Bool("atrest-migrate", false, "Encrypt plaintext credentials/proxy passwords/settings at rest in batches and exit")
	atRestVerify := flag.Bool("atrest-verify", false, "Read-only report of remaining plaintext at-rest rows and exit")
	atRestTables := flag.String("atrest-tables", atrestmigrate.DefaultTables, "Comma-separated tables for -atrest-migrate/-atrest-verify (accounts,proxies,settings)")
	atRestBatch := flag.Int("atrest-batch", atrestmigrate.DefaultBatchSize, "Rows per batch for -atrest-migrate")
	atRestDryRun := flag.Bool("atrest-dry-run", true, "Only count rows for -atrest-migrate; set =false to write (dry-run by default)")
	atRestForceLegacyPrefix := flag.Bool("atrest-force-legacy-prefix", false, "Explicitly seal undecryptable enc:v2:-prefixed legacy plaintext values in JSON settings (default false keeps fail-closed verification)")
	resetAdmin2FA := flag.Bool("reset-admin-2fa", false, "Recover a forgotten administrator TOTP configuration and exit")
	clearAdminPasskeys := flag.Bool("clear-admin-passkeys", false, admin2FAClearPasskeysUsage)
	issueAdmin2FACode := flag.Bool("issue-admin-2fa-code", false, "Issue a one-time administrator TOTP disable authorization code and exit")
	resetAdminUserID := flag.Int64("user-id", 0, "Administrator user ID for -reset-admin-2fa or -issue-admin-2fa-code")
	confirmAdmin2FAReset := flag.Bool("confirm", false, "Confirm administrator TOTP recovery or TOTP installation key export")
	exportTOTPKey := flag.Bool("export-totp-key", false, "Print the transitional database TOTP installation key and the environment migration steps, then exit")
	flag.Parse()
	if *atRestMigrate || *atRestVerify {
		if *atRestMigrate && *atRestVerify {
			log.Fatal("-atrest-migrate and -atrest-verify are mutually exclusive")
		}
		runAtRestCommand(*atRestMigrate, *atRestVerify, *atRestTables, *atRestBatch, *atRestDryRun, *atRestForceLegacyPrefix)
		return
	}
	if handled, err := dispatchTOTPKeyExport(flag.CommandLine, *exportTOTPKey, *confirmAdmin2FAReset, runTOTPKeyExportCommand); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if handled, err := dispatchAdmin2FAApproval(flag.CommandLine, *issueAdmin2FACode, *resetAdminUserID, runAdmin2FAApprovalCommand); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if handled, err := dispatchAdmin2FAReset(flag.CommandLine, *resetAdmin2FA, *resetAdminUserID, *confirmAdmin2FAReset, *clearAdminPasskeys, runAdmin2FAResetCommand); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if *migrateOnly && *checkMigrations {
		log.Fatal("-migrate-only and -check-migrations are mutually exclusive")
	}

	if *showVersion {
		log.Printf("Sub2API %s (commit: %s, built: %s)\n", Version, Commit, Date)
		return
	}
	if service.CryptoAdminTestMode() && (*setupMode || *migrateOnly) {
		log.Fatal("read-only crypto test mode forbids setup and migration writes")
	}

	// CLI setup mode
	if *setupMode {
		if err := setup.RunCLI(); err != nil {
			log.Fatalf("Setup failed: %v", err)
		}
		return
	}
	if *migrateOnly || *checkMigrations {
		runMigrationCommand(*checkMigrations)
		return
	}

	// Check if setup is needed
	if setup.NeedsSetup() {
		if service.CryptoAdminTestMode() {
			log.Fatal("read-only crypto test mode requires an installed configuration or SKIP_SETUP=true; setup is unavailable")
		}
		// Check if auto-setup is enabled (for Docker deployment)
		if setup.AutoSetupEnabled() {
			log.Println("Auto setup mode enabled...")
			if err := setup.AutoSetupFromEnv(); err != nil {
				log.Fatalf("Auto setup failed: %v", err)
			}
			// Continue to main server after auto-setup
		} else {
			log.Println("First run detected, starting setup wizard...")
			runSetupServer()
			return
		}
	}

	// Normal server mode
	runMainServer()
}

func runMigrationCommand(validateOnly bool) {
	cfg, err := config.LoadForBootstrap()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// 协议转换层的 max_output_tokens 下限来自配置；启动时注入一次。
	apicompat.SetMinOutputTokens(cfg.Gateway.MinOutputTokens)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := repository.RunConfiguredMigrations(ctx, cfg, validateOnly); err != nil {
		if validateOnly {
			log.Fatalf("Migration validation failed: %v", err)
		}
		log.Fatalf("Database migration failed: %v", err)
	}
	if validateOnly {
		log.Println("Database migrations are current")
		return
	}
	log.Println("Database migrations applied successfully")
}

func runSetupServer() {
	r := gin.New()
	r.Use(middleware.Recovery())
	r.Use(middleware.CORS(config.CORSConfig{}))
	r.Use(middleware.SecurityHeaders(config.CSPConfig{Enabled: true, Policy: config.DefaultCSPPolicy}, nil))

	// Register setup routes
	setup.RegisterRoutes(r)

	// Serve embedded frontend if available
	if web.HasEmbeddedFrontend() {
		r.Use(web.ServeEmbeddedFrontend())
	}

	// Get server address from config.yaml or environment variables (SERVER_HOST, SERVER_PORT)
	// This allows users to run setup on a different address if needed
	addr := config.GetServerAddress()
	log.Printf("Setup wizard available at http://%s", addr)
	log.Println("Complete the setup wizard to configure Sub2API")

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	server := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
		Protocols:         protocols,
	}

	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Failed to start setup server: %v", err)
	}
}

func runMainServer() {
	defer func() {
		if rec := recover(); rec != nil {
			_, _ = os.Stderr.WriteString("STARTUP PANIC: ")
			_, _ = os.Stderr.WriteString(strings.TrimSpace(toStartupString(rec)))
			_, _ = os.Stderr.WriteString("\n")
			_, _ = os.Stderr.Write(debug.Stack())
			os.Exit(2)
		}
	}()
	cfg, err := config.LoadForBootstrap()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// 协议转换层的 max_output_tokens 下限来自配置；启动时注入一次。
	apicompat.SetMinOutputTokens(cfg.Gateway.MinOutputTokens)
	// 无 usage 的异常结束/客户端断连按请求体估算输入时的缓存读占比：
	// 全协议默认 0 = 不臆造缓存折扣，避免未收到上游 usage 时按 95% 缓存价倒挂。
	service.SetOpenAIIncompleteInputCacheReadPercent(cfg.Billing.OpenAIIncompleteInputCacheReadPercent)
	service.SetAnthropicIncompleteInputCacheReadPercent(cfg.Billing.AnthropicIncompleteInputCacheReadPercent)
	service.SetGeminiIncompleteInputCacheReadPercent(cfg.Billing.GeminiIncompleteInputCacheReadPercent)
	if err := logger.Init(logger.OptionsFromConfig(cfg.Log)); err != nil {
		log.Fatalf("Failed to initialize logger: %v", err)
	}
	if cfg.RunMode == config.RunModeSimple {
		log.Println("⚠️  WARNING: Running in SIMPLE mode - billing and quota checks are DISABLED")
	}

	buildInfo := handler.BuildInfo{
		Version:   Version,
		BuildType: BuildType,
	}

	app, err := initializeApplication(buildInfo)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer app.Cleanup()
	profiler, err := startPprofServerFromEnv()
	if err != nil {
		_, _ = os.Stderr.WriteString("Failed to start pprof diagnostics: " + err.Error() + "\n")
		log.Fatalf("Failed to start pprof diagnostics: %v", err)
	}
	if profiler != nil {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := profiler.Shutdown(ctx); err != nil {
				log.Printf("Failed to stop pprof diagnostics: %v", err)
			}
		}()
	}
	var startPluginManager func(context.Context) error
	if app.PluginManager != nil {
		startPluginManager = app.PluginManager.Start
	}
	var startPromptAudit func(context.Context) error
	if app.PromptAudit != nil {
		startPromptAudit = app.PromptAudit.Start
	}
	startOptionalBackgroundServices(startPluginManager, startPromptAudit)

	// 启动服务器
	go func() {
		if err := app.Server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_, _ = os.Stderr.WriteString("Failed to start server: " + err.Error() + "\n")
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	log.Printf("Server started on %s", app.Server.Addr)

	// 等待中断信号
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down server...")

	shutdownTimeout := shutdownTimeoutFromEnv(os.Getenv("SERVER_SHUTDOWN_TIMEOUT_SECONDS"))
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := app.Server.Shutdown(ctx); err != nil {
		log.Printf("Server forced to shutdown: %v", err)
	}
	routerStopCtx, cancelRouterStop := context.WithTimeout(context.Background(), 5*time.Second)
	server.ShutdownRouterTasks(routerStopCtx)
	cancelRouterStop()

	log.Println("Server exited")
}

const (
	// 默认按 60 分钟排空：网关有大量流式（SSE）请求，一次对话可能持续
	// 几十分钟。Shutdown 会先停止接受新连接，再等在途请求自然结束，
	// 等待窗口太短会在流还没写完时直接杀掉进程，表现为用户侧断连。
	defaultShutdownTimeout = 60 * time.Minute
	minShutdownTimeout     = 5 * time.Second
	// 上限覆盖默认值，允许运维按需再调大。仍保留上限，
	// 避免一个错误的环境变量让进程永不退出。
	maxShutdownTimeout = 6 * time.Hour
)

func shutdownTimeoutFromEnv(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultShutdownTimeout
	}
	parsed, err := time.ParseDuration(raw + "s")
	if err != nil || parsed < minShutdownTimeout || parsed > maxShutdownTimeout {
		return defaultShutdownTimeout
	}
	return parsed
}
