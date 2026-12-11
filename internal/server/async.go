package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"edge-image/internal/allowlist"
	"edge-image/internal/cache"
	"edge-image/internal/config"
	"edge-image/internal/fetcher"
	"edge-image/internal/limiter"
	"edge-image/internal/nsfw"
)

// asyncBatchRequest is the incoming request when callbackUrl is present.
type asyncBatchRequest struct {
	Items       []batchRequestItem `json:"items"`
	CallbackURL string             `json:"callbackUrl"`
	JobID       string             `json:"jobId"`
}

// callbackPayload is what Edge-Images POSTs back to the caller after processing.
type callbackPayload struct {
	JobID     string                       `json:"jobId"`
	Status    string                       `json:"status"`
	Items     []callbackItem               `json:"items"`
	Results   map[string]batchResponseItem `json:"results"`
	Timestamp string                       `json:"timestamp"`
}

// callbackItem records the original request item so the receiver can map results back.
// Inline base64 payloads are intentionally not echoed.
type callbackItem struct {
	UUID        string                 `json:"uuid"`
	URL         string                 `json:"url"`
	ContentType string                 `json:"contentType,omitempty"`
	Params      map[string]interface{} `json:"params"`
}

// AsyncBatchHandler processes batches asynchronously and POSTs results to a callback URL.
type AsyncBatchHandler struct {
	runner *batchRunner
	wg     sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
}

func NewAsyncBatchHandler(cfg config.PlatformConfig, al *allowlist.Allowlist, c *cache.Cache, f *fetcher.Fetcher, classifier nsfw.Classifier, lim *limiter.Limiter, log *slog.Logger) *AsyncBatchHandler {
	ctx, cancel := context.WithCancel(context.Background())
	return &AsyncBatchHandler{
		runner: newBatchRunner(cfg, al, c, f, classifier, lim, log),
		ctx:    ctx,
		cancel: cancel,
	}
}

// WithNSFWService replaces the handler's NSFWService with a shared instance.
func (h *AsyncBatchHandler) WithNSFWService(s *NSFWService) *AsyncBatchHandler {
	if s != nil {
		h.runner.nsfw = s
	}
	return h
}

// Shutdown waits for all accepted background batch jobs to finish, or cancels
// them if ctx expires first. Call after http.Server.Shutdown so no new jobs
// can be accepted.
func (h *AsyncBatchHandler) Shutdown(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		h.cancel()
		return nil
	case <-ctx.Done():
		h.cancel()
		<-done
		return ctx.Err()
	}
}

func (h *AsyncBatchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		sendJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method Not Allowed"})
		return
	}

	body, ok := readBatchBody(w, r)
	if !ok {
		return
	}

	var req asyncBatchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "Request body must be JSON"})
		return
	}

	if len(req.Items) == 0 {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "items array is required"})
		return
	}

	if len(req.Items) > maxAsyncBatchImages {
		sendJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("Maximum %d images allowed per async batch", maxAsyncBatchImages),
		})
		return
	}

	if req.CallbackURL == "" {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "callbackUrl is required"})
		return
	}

	if err := validateCallbackURL(req.CallbackURL); err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	jobID := req.JobID
	if jobID == "" {
		jobID = fmt.Sprintf("ej-%d", time.Now().UnixNano())
	}

	// Validate items
	if msg := validateBatchItems(req.Items); msg != "" {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}

	log := h.runner.log.With("jobId", jobID, "batchSize", len(req.Items), "callbackUrl", req.CallbackURL)
	log.Info("asyncBatch.request.received")

	// Return immediately — processing happens in background
	sendJSON(w, http.StatusAccepted, map[string]string{
		"jobId":  jobID,
		"status": "accepted",
	})

	// Process in background
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.processAsync(jobID, req.Items, req.CallbackURL, log)
	}()
}

func (h *AsyncBatchHandler) processAsync(jobID string, items []batchRequestItem, callbackURL string, log *slog.Logger) {
	start := time.Now()

	// The HTTP request context is already finished by the time this runs.
	response := h.runner.process(h.ctx, items, log)

	elapsed := time.Since(start)
	log.Info("asyncBatch.processing.complete", "duration", elapsed.String(), "count", len(items))

	// Build callback items (preserves original request for each UUID)
	callbackItems := make([]callbackItem, len(items))
	for i, item := range items {
		callbackItems[i] = callbackItem{
			UUID:        item.UUID,
			URL:         item.URL,
			ContentType: item.ContentType,
			Params:      item.Params,
		}
	}

	// Determine status
	status := "completed"
	for _, r := range response {
		if !r.Success {
			status = "partial"
			break
		}
	}

	payload := callbackPayload{
		JobID:     jobID,
		Status:    status,
		Items:     callbackItems,
		Results:   response,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	h.sendCallback(callbackURL, payload, log)
}

func (h *AsyncBatchHandler) sendCallback(callbackURL string, payload callbackPayload, log *slog.Logger) {
	data, err := json.Marshal(payload)
	if err != nil {
		log.Error("asyncBatch.callback.marshal_failed", "error", err)
		return
	}

	allowPrivate := strings.EqualFold(os.Getenv("CALLBACK_ALLOW_PRIVATE"), "true")
	transport := &http.Transport{
		DialContext: safeCallbackDialContext(allowPrivate),
	}
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: transport,
		// Do not follow redirects on webhook callbacks to prevent SSRF via redirect.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Retry up to 3 times with exponential backoff
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			delay := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-h.ctx.Done():
				timer.Stop()
				log.Warn("asyncBatch.callback.canceled", "jobId", payload.JobID)
				return
			}
		}

		req, err := http.NewRequestWithContext(h.ctx, http.MethodPost, callbackURL, bytes.NewReader(data))
		if err != nil {
			log.Error("asyncBatch.callback.request_failed", "error", err, "attempt", attempt+1)
			continue
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("X-Job-ID", payload.JobID)
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; EdgeImage/1.0)")

		resp, err := client.Do(req)
		if err != nil {
			log.Warn("asyncBatch.callback.send_failed", "error", err, "attempt", attempt+1)
			continue
		}
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			log.Info("asyncBatch.callback.delivered", "status", resp.StatusCode, "attempt", attempt+1)
			return
		}

		log.Warn("asyncBatch.callback.rejected", "status", resp.StatusCode, "attempt", attempt+1)
	}

	log.Error("asyncBatch.callback.all_retries_failed", "jobId", payload.JobID, "callbackUrl", callbackURL)
}

func validateCallbackURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return fmt.Errorf("callbackUrl must be a valid http/https URL")
	}

	if strings.EqualFold(os.Getenv("CALLBACK_ALLOW_PRIVATE"), "true") {
		return nil
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("callbackUrl host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedCallbackIP(ip) {
			return fmt.Errorf("callbackUrl host is not allowed")
		}
	}
	return nil
}

func isDisallowedCallbackIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// safeCallbackDialContext resolves the target hostname at dial time and
// rejects private/loopback/link-local IPs to prevent SSRF and DNS rebinding.
func safeCallbackDialContext(allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if allowPrivate {
		return dialer.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if isDisallowedCallbackIP(ip) {
				return nil, fmt.Errorf("callbackUrl host is not allowed")
			}
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("callbackUrl host did not resolve")
		}
		for _, ipAddr := range ips {
			if isDisallowedCallbackIP(ipAddr.IP) {
				return nil, fmt.Errorf("callbackUrl resolved to disallowed IP")
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}
