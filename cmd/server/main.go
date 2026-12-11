package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"edge-image/internal/allowlist"
	"edge-image/internal/cache"
	"edge-image/internal/config"
	"edge-image/internal/fetcher"
	"edge-image/internal/limiter"
	"edge-image/internal/logger"
	"edge-image/internal/nsfw"
	"edge-image/internal/nsfw/onnx"
	"edge-image/internal/processor"
	"edge-image/internal/server"
)

func main() {
	log := logger.Default()

	cfg := config.Load()
	log.Info("server: config loaded",
		"maxDimension", cfg.MaxDimension,
		"defaultQuality", cfg.DefaultQuality,
		"cacheType", cfg.Cache.Type,
		"cacheMemoryMB", cfg.Cache.MaxMemoryMB,
		"cacheDiskGB", cfg.Cache.MaxDiskGB,
	)

	processor.InitVips()
	defer processor.ShutdownVips()

	var c *cache.Cache
	if cfg.Cache.Type != "none" {
		basePath := "/data"
		if cfg.Cache.MaxDiskGB <= 0 {
			basePath = ""
		}
		var err error
		c, err = cache.New(cfg.Cache.MaxMemoryMB, cfg.Cache.MaxDiskGB, basePath, log)
		if err != nil {
			log.Error("server: cache init failed, continuing without cache", "error", err)
		} else {
			log.Info("server: cache enabled",
				"memoryMB", cfg.Cache.MaxMemoryMB,
				"diskGB", cfg.Cache.MaxDiskGB,
			)
			c.Cleanup()
		}
	}
	if c != nil {
		defer c.Close()
	}

	al := allowlist.NewFromEnv()
	f := fetcher.New(log).WithAllowlist(al)

	var classifier nsfw.Classifier
	if cfg.NSFW.DisabledReason != "" {
		log.Error("nsfw: disabled", "reason", cfg.NSFW.DisabledReason)
	} else {
		cl, err := onnx.New(onnx.Config{
			ModelPath:   cfg.NSFW.ModelPath,
			ORTLibPath:  cfg.NSFW.ORTLibPath,
			Threshold:   cfg.NSFW.Threshold,
			Concurrency: cfg.NSFW.Concurrency,
		}, log)
		if err != nil {
			log.Error("nsfw: classifier init failed; nsfw requests will return 503", "error", err)
		} else {
			classifier = cl
			// LIFO: Close runs before Shutdown, which releases the ORT environment.
			defer onnx.Shutdown()
			defer cl.Close()
			log.Info("nsfw: classifier ready", "modelId", cl.ModelID(), "threshold", cl.Threshold())
		}
	}
	if cfg.NSFW.ConcurrencyWarning {
		log.Warn("nsfw: invalid NSFW_CONCURRENCY, using default", "concurrency", cfg.NSFW.Concurrency)
	}

	// Share one NSFWService across all handlers so NSFW_CONCURRENCY is a
	// process-wide cap on concurrent full-resolution decodes and inferences.
	nsfwSvc := server.NewNSFWService(classifier, c, log, cfg.NSFW.Concurrency)

	imageHandler := server.NewHandler(cfg, al, c, f, classifier, log).WithNSFWService(nsfwSvc)
	// One limiter shared by the sync and async batch handlers, so
	// BATCH_CONCURRENCY is a process-wide cap.
	batchLimit := limiter.New(cfg.BatchConcurrency)
	batchHandler := server.NewBatchHandler(cfg, al, c, f, classifier, batchLimit, log).WithNSFWService(nsfwSvc)
	asyncBatchHandler := server.NewAsyncBatchHandler(cfg, al, c, f, classifier, batchLimit, log).WithNSFWService(nsfwSvc)

	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	mux.Handle("/api/media/", imageHandler)
	mux.Handle("/api/batch", batchHandler)
	mux.Handle("/api/batch/async", asyncBatchHandler)

	publicDir := "./public"
	if dir := os.Getenv("PUBLIC_DIR"); dir != "" {
		publicDir = dir
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.ServeFile(w, r, publicDir+r.URL.Path)
			return
		}
		http.ServeFile(w, r, publicDir+"/index.html")
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 180 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)

	go func() {
		log.Info("server: listening", "addr", ":"+port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("server: listen failed", "error", err)
			os.Exit(1)
		}
	}()

	<-done
	log.Info("server: shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Error("server: shutdown failed", "error", err)
	}
	if err := asyncBatchHandler.Shutdown(ctx); err != nil {
		log.Error("server: async batch shutdown timed out", "error", err)
	}

	log.Info("server: stopped")
}
