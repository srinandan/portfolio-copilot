package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

func main() {
	InitLogger()

	// Initialize OpenTelemetry: installs the W3C propagator (always) and, when a
	// destination is configured, a TracerProvider backed by the OTLP exporter
	// (OTEL_EXPORTER_OTLP_ENDPOINT) or the Cloud Trace exporter. replayTP re-emits
	// browser spans as real spans; nil when export is disabled. Shutdown flushes.
	ctx := context.Background()
	shutdownTracing, replayTP, err := InitTracing(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "tracing init failed; continuing without span export", "error", err)
	}
	defer func() { _ = shutdownTracing(context.Background()) }()

	r := gin.New()

	// Configure trusted proxies (Gin security best practice: disallow untrusted proxy spoofing by default)
	if trustedProxies := os.Getenv("TRUSTED_PROXIES"); trustedProxies != "" {
		_ = r.SetTrustedProxies(strings.Split(trustedProxies, ","))
	} else {
		_ = r.SetTrustedProxies(nil)
	}

	// 8 MiB max memory for multipart uploads before spooling to temp files
	r.MaxMultipartMemory = 8 << 20

	// otelgin first so the server span (with any extracted `traceparent`) is in
	// the request context for the logging middleware and all handlers.
	r.Use(
		otelgin.Middleware(serviceName()),
		SecurityHeadersMiddleware(),
		StructuredLogMiddleware(),
		gin.Recovery(),
	)

	srv := NewServer()
	defer func() { _ = srv.Close() }()
	ti := NewTelemetryIngest(replayTP)

	// Health check endpoint for Cloud Run
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status": "ok",
		})
	})

	// Data and governance API routes behind IAP identity extraction/enforcement and same-origin CSRF protection.
	api := r.Group("/api", IAPIdentityMiddleware(srv.RequireIAP, srv.IAPJWTAudience), SameOriginMiddleware())
	api.GET("/me", srv.HandleGetMe)
	api.GET("/holdings", srv.HandleGetHoldings)
	api.GET("/spending_report", srv.HandleGetSpendingReport)
	api.GET("/drift_report", srv.HandleGetDriftReport)
	api.GET("/documents", srv.HandleGetDocuments)
	api.POST("/documents", MaxBodySizeMiddleware(10<<20), srv.HandleUploadDocument)
	api.GET("/profile", srv.HandleGetUserProfile)
	api.POST("/profile", MaxBodySizeMiddleware(1<<20), RequireJSONContentTypeMiddleware(), srv.HandleSetUserProfile)
	api.GET("/broker/alpaca", srv.HandleGetAlpacaBrokerStatus)
	api.PUT("/broker/alpaca", MaxBodySizeMiddleware(16<<10), RequireJSONContentTypeMiddleware(), srv.HandleSetAlpacaBrokerCredentials)
	api.DELETE("/broker/alpaca", srv.HandleDeleteAlpacaBrokerCredentials)
	api.POST("/profile/w2/upload", MaxBodySizeMiddleware(10<<20), srv.HandleUploadW2)
	api.GET("/profile/w2", srv.HandleGetW2Documents)
	api.DELETE("/profile/w2/:id", srv.HandleDeleteW2Document)
	api.POST("/profile/w2/:id/apply", srv.HandleApplyW2ToProfile)
	api.GET("/onboarding", srv.HandleGetOnboarding)

	// Agent bridge: streams A2A v1.0 turns from portfolio-copilot-agent (Cloud Run IAP)
	// and enforces HITL trade approval + Alpaca paper execution strictly in trusted Go.
	api.POST("/plan", MaxBodySizeMiddleware(1<<20), RequireJSONContentTypeMiddleware(), func(c *gin.Context) {
		var req PlanRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		srv.HandlePlanA2A(c, req)
	})
	api.POST("/plan/resume", MaxBodySizeMiddleware(1<<20), RequireJSONContentTypeMiddleware(), func(c *gin.Context) {
		var req PlanRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if req.InterruptID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "interrupt_id is required for resume"})
			return
		}
		srv.HandlePlanResumeA2A(c, req)
	})

	// Structured wizard submission: persists IPS, liabilities, and audit log directly in Go.
	api.POST("/onboarding", MaxBodySizeMiddleware(1<<20), RequireJSONContentTypeMiddleware(), srv.HandleApplyOnboarding)

	// Synchronous advisory equity analysis (deterministic DCF + suitability in Go).
	api.POST("/analysis/equity", MaxBodySizeMiddleware(1<<20), RequireJSONContentTypeMiddleware(), srv.HandleAnalyzeEquity)

	// Browser telemetry sink: the SPA posts its client spans here so they
	// correlate with server/orchestrator spans of the same trace. See telemetry.go.
	api.POST("/telemetry/v1/traces", MaxBodySizeMiddleware(256<<10), RequireJSONContentTypeMiddleware(), ti.HandleIngestTraces)

	// OAuth 3LO callback proxy: Auth Manager redirects the browser here after consent;
	// mounted behind IAPIdentityMiddleware so pending consents stay strictly bound to
	// the initiating IAP user before calling POST /v1/auth/finalize.
	authCallback := r.Group("/auth", IAPIdentityMiddleware(srv.RequireIAP, srv.IAPJWTAudience))
	authCallback.GET("/callback", srv.HandleAuthCallbackGet)
	authCallback.POST("/callback", srv.HandleAuthCallbackPost)
	api.GET("/auth/resume", srv.HandleAuthResume)

	// Mount SPA static file serving and Vue client route fallback
	setupSPARoutes(r, "")

	// Run on dynamic PORT (Cloud Run default: 8080)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	if err := r.Run(":" + port); err != nil {
		panic(err)
	}
}
