package config

import "testing"

func clearNSFWEnv(t *testing.T) {
	t.Helper()
	t.Setenv("NSFW_MODEL_PATH", "")
	t.Setenv("ONNXRUNTIME_LIB_PATH", "")
	t.Setenv("NSFW_THRESHOLD", "")
	t.Setenv("NSFW_CONCURRENCY", "")
}

func TestLoadNSFWDefaults(t *testing.T) {
	clearNSFWEnv(t)

	cfg := Load()
	if cfg.NSFW.ModelPath != "/data/models/nsfw_detection_2_mini.onnx" {
		t.Fatalf("ModelPath = %q", cfg.NSFW.ModelPath)
	}
	if cfg.NSFW.ORTLibPath != "" {
		t.Fatalf("ORTLibPath = %q", cfg.NSFW.ORTLibPath)
	}
	if cfg.NSFW.Threshold != 0.5 {
		t.Fatalf("Threshold = %v", cfg.NSFW.Threshold)
	}
	if cfg.NSFW.Concurrency != 2 {
		t.Fatalf("Concurrency = %d", cfg.NSFW.Concurrency)
	}
	if cfg.NSFW.DisabledReason != "" {
		t.Fatalf("DisabledReason = %q", cfg.NSFW.DisabledReason)
	}
	if cfg.NSFW.ConcurrencyWarning {
		t.Fatal("ConcurrencyWarning = true")
	}
}

func TestLoadNSFWInvalidThreshold(t *testing.T) {
	for _, raw := range []string{"abc", "NaN", "-0.1", "1.1", "Inf"} {
		t.Run(raw, func(t *testing.T) {
			clearNSFWEnv(t)
			t.Setenv("NSFW_THRESHOLD", raw)

			cfg := Load()
			if cfg.NSFW.DisabledReason == "" {
				t.Fatalf("DisabledReason is empty for NSFW_THRESHOLD=%q", raw)
			}
		})
	}
}

func TestLoadNSFWValidThreshold(t *testing.T) {
	clearNSFWEnv(t)
	t.Setenv("NSFW_THRESHOLD", "0.65")

	cfg := Load()
	if cfg.NSFW.DisabledReason != "" {
		t.Fatalf("DisabledReason = %q", cfg.NSFW.DisabledReason)
	}
	if cfg.NSFW.Threshold != 0.65 {
		t.Fatalf("Threshold = %v", cfg.NSFW.Threshold)
	}
}

func TestLoadNSFWInvalidConcurrency(t *testing.T) {
	for _, raw := range []string{"0", "abc", "-2"} {
		t.Run(raw, func(t *testing.T) {
			clearNSFWEnv(t)
			t.Setenv("NSFW_CONCURRENCY", raw)

			cfg := Load()
			if !cfg.NSFW.ConcurrencyWarning {
				t.Fatalf("ConcurrencyWarning = false for NSFW_CONCURRENCY=%q", raw)
			}
			if cfg.NSFW.Concurrency != 2 {
				t.Fatalf("Concurrency = %d, want 2", cfg.NSFW.Concurrency)
			}
		})
	}
}

func TestLoadNSFWValidConcurrency(t *testing.T) {
	clearNSFWEnv(t)
	t.Setenv("NSFW_CONCURRENCY", "4")

	cfg := Load()
	if cfg.NSFW.ConcurrencyWarning {
		t.Fatal("ConcurrencyWarning = true")
	}
	if cfg.NSFW.Concurrency != 4 {
		t.Fatalf("Concurrency = %d, want 4", cfg.NSFW.Concurrency)
	}
}

func TestLoadNSFWPaths(t *testing.T) {
	clearNSFWEnv(t)
	t.Setenv("NSFW_MODEL_PATH", "/x/model.onnx")
	t.Setenv("ONNXRUNTIME_LIB_PATH", "/y/libonnxruntime.so")

	cfg := Load()
	if cfg.NSFW.ModelPath != "/x/model.onnx" {
		t.Fatalf("ModelPath = %q", cfg.NSFW.ModelPath)
	}
	if cfg.NSFW.ORTLibPath != "/y/libonnxruntime.so" {
		t.Fatalf("ORTLibPath = %q", cfg.NSFW.ORTLibPath)
	}
}

func TestLoadBatchConcurrency(t *testing.T) {
	cases := map[string]int{
		"":    DefaultBatchConcurrency,
		"abc": DefaultBatchConcurrency,
		"0":   DefaultBatchConcurrency,
		"-3":  DefaultBatchConcurrency,
		"8":   8,
	}
	for raw, want := range cases {
		t.Run("raw="+raw, func(t *testing.T) {
			clearNSFWEnv(t)
			t.Setenv("BATCH_CONCURRENCY", raw)

			if got := Load().BatchConcurrency; got != want {
				t.Fatalf("BatchConcurrency = %d, want %d", got, want)
			}
		})
	}
}

func TestLoadCacheZeroAndType(t *testing.T) {
	clearNSFWEnv(t)
	t.Setenv("CACHE_TYPE", "none")
	t.Setenv("CACHE_MAX_MEMORY_MB", "0")
	t.Setenv("CACHE_MAX_DISK_GB", "0")

	cfg := Load()
	if cfg.Cache.Type != "none" {
		t.Fatalf("Cache.Type = %q, want none", cfg.Cache.Type)
	}
	if cfg.Cache.MaxMemoryMB != 0 {
		t.Fatalf("Cache.MaxMemoryMB = %d, want 0", cfg.Cache.MaxMemoryMB)
	}
	if cfg.Cache.MaxDiskGB != 0 {
		t.Fatalf("Cache.MaxDiskGB = %d, want 0", cfg.Cache.MaxDiskGB)
	}
}
