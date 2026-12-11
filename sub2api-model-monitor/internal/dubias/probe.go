// Package dubias collects and scores model fingerprints. Provider credentials are
// used only on the configured model gateway, never on the data distribution URL.
package dubias

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
)

const SDKVersion = "v0.2.2"
const maxResponse = 2 << 20

type Config struct {
	BaseURL, APIKey, Model, Protocol, Effort, ServiceTier string
	Stream                                                bool
	Timeout                                               time.Duration
}

type Sample struct {
	Text                             string
	ExpectedCount, Count, HTTPStatus int
	RequestIDs                       []string
	ResponseID, ResponseModel        string
	// ClientRequestID comes from the Sub2API middleware response header.
	ClientRequestID string
	Duration        time.Duration
}

func Challenges() ([]lmfpd.Challenge, error) { return lmfpd.GenerateChallenges(3) }

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_.:/+-]{1,256}$`)

func (s *Sample) addID(id string) {
	if len(s.RequestIDs) < 12 && safeID.MatchString(id) && !slices.Contains(s.RequestIDs, id) {
		s.RequestIDs = append(s.RequestIDs, id)
	}
}

func noRedirect(c *http.Client) *http.Client {
	if c == nil {
		c = http.DefaultClient
	}
	return &http.Client{Transport: c.Transport, Timeout: c.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func Collect(ctx context.Context, client *http.Client, cfg Config, challenge lmfpd.Challenge) (sample Sample, err error) {
	start := time.Now()
	defer func() { sample.Duration = time.Since(start) }()
	sample.ExpectedCount = challenge.ExpectedCount
	if challenge.ExpectedCount < 1 || challenge.Prompt == "" {
		return sample, errors.New("invalid challenge")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	config := lmfpd.DetectConfig{API: lmfpd.API(cfg.Protocol), BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, Effort: cfg.Effort, ServiceTier: cfg.ServiceTier, Strict: true, NoStream: !cfg.Stream}
	built, err := lmfpd.BuildRequest(config, challenge.Prompt)
	if err != nil {
		return sample, errors.New("invalid Dubias request configuration")
	}
	body, err := json.Marshal(built.Body)
	if err != nil {
		return sample, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, built.URL, bytes.NewReader(body))
	if err != nil {
		return sample, errors.New("invalid probe endpoint")
	}
	for key, value := range built.Headers {
		req.Header.Set(key, value)
	}
	resp, err := noRedirect(client).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return sample, ctx.Err()
		}
		return sample, errors.New("probe transport failed")
	}
	defer resp.Body.Close()
	sample.HTTPStatus = resp.StatusCode
	if ids := resp.Header.Values("X-Client-Request-ID"); len(ids) == 1 && safeID.MatchString(ids[0]) {
		sample.ClientRequestID = ids[0]
	}
	for _, k := range []string{"X-Request-Id", "Request-Id", "X-Upstream-Request-Id", "X-Goog-Request-Id"} {
		for _, v := range resp.Header.Values(k) {
			sample.addID(v)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return sample, fmt.Errorf("probe HTTP %d", resp.StatusCode)
	}
	reader := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	format := cfg.Protocol
	if format == "" {
		format = "responses"
	}
	state := parser{sample: &sample, format: format}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch ct {
	case "text/event-stream":
		err = state.readSSE(reader)
	case "application/json", "":
		var data []byte
		data, err = io.ReadAll(reader)
		if err == nil {
			err = state.event(data, false)
		}
	default:
		return sample, errors.New("unsupported probe response type")
	}
	if reader.N <= 0 {
		return sample, errors.New("probe response too large")
	}
	if ctx.Err() != nil {
		return sample, ctx.Err()
	}
	if err != nil {
		return sample, err
	}
	if !state.done || !state.normal {
		return sample, errors.New("probe response did not complete normally")
	}
	sample.Text = state.text.String()
	sample.Count = len(lmfpd.ParseNumbers(sample.Text))
	if sample.Count < minimumCount(sample.ExpectedCount) {
		return sample, errors.New("insufficient valid challenge integers")
	}
	return sample, nil
}

// Same minimum used by Dubias strict scoring. Strictness additionally requires a
// normal protocol completion for each of three independent challenges.
func minimumCount(n int) int { return max(80, (55*n+99)/100) }

type parser struct {
	sample       *Sample
	format       string
	text         strings.Builder
	normal, done bool
}
type object map[string]any

func field(o object, k string) string { v, _ := o[k].(string); return v }
func child(o object, k string) object { v, _ := o[k].(map[string]any); return v }
func objects(o object, k string) []object {
	list, _ := o[k].([]any)
	out := make([]object, 0, len(list))
	for _, v := range list {
		if item, ok := v.(map[string]any); ok {
			out = append(out, item)
		}
	}
	return out
}
func (p *parser) metadata(o object) {
	for _, k := range []string{"request_id", "requestId"} {
		p.sample.addID(field(o, k))
	}
	for _, k := range []string{"id", "responseId"} {
		if id := field(o, k); safeID.MatchString(id) {
			p.sample.ResponseID = id
			p.sample.addID(id)
		}
	}
	for _, k := range []string{"model", "modelVersion"} {
		if m := field(o, k); m != "" && len(m) <= 256 {
			p.sample.ResponseModel = m
		}
	}
}
func (p *parser) readSSE(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxResponse+1)
	var lines []string
	flush := func() error {
		if len(lines) == 0 {
			return nil
		}
		data := strings.Join(lines, "\n")
		lines = nil
		if strings.TrimSpace(data) == "[DONE]" {
			if p.format != "chat_completions" {
				return errors.New("unexpected stream terminator")
			}
			p.done = true
			return nil
		}
		return p.event([]byte(data), true)
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			if p.done {
				return nil
			}
			continue
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			lines = append(lines, strings.TrimPrefix(data, " "))
		}
	}
	if scanner.Err() != nil {
		return errors.New("could not read probe event stream")
	}
	return flush()
}
func (p *parser) event(payload []byte, stream bool) error {
	var o object
	if err := json.Unmarshal(payload, &o); err != nil || o == nil {
		return errors.New("malformed probe JSON")
	}
	if o["error"] != nil || field(o, "type") == "error" {
		return errors.New("probe reported an upstream error")
	}
	if p.format != "responses" || !stream {
		p.metadata(o)
	} else {
		p.sample.addID(field(o, "request_id"))
	}
	switch p.format {
	case "responses":
		return p.responses(o, stream)
	case "chat_completions":
		for _, choice := range objects(o, "choices") {
			if index, ok := choice["index"].(float64); ok && index != 0 {
				continue
			}
			content := child(choice, "message")
			if stream {
				content = child(choice, "delta")
			}
			if field(content, "refusal") != "" {
				return errors.New("challenge refused")
			}
			p.text.WriteString(field(content, "content"))
			if reason := field(choice, "finish_reason"); reason != "" {
				p.normal = reason == "stop"
				p.done = !stream
			}
			break
		}
	case "messages":
		if !stream {
			p.text.WriteString(partsText(o, "content", "text"))
			p.normal = field(o, "stop_reason") == "end_turn"
			p.done = true
			break
		}
		switch field(o, "type") {
		case "message_start":
			p.metadata(child(o, "message"))
		case "content_block_start":
			b := child(o, "content_block")
			if field(b, "type") == "text" {
				p.text.WriteString(field(b, "text"))
			}
		case "content_block_delta":
			d := child(o, "delta")
			if field(d, "type") == "text_delta" {
				p.text.WriteString(field(d, "text"))
			}
		case "message_delta":
			p.normal = field(child(o, "delta"), "stop_reason") == "end_turn"
		case "message_stop":
			p.done = true
		}
	case "gemini":
		reason := field(child(o, "promptFeedback"), "blockReason")
		if reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
			return errors.New("challenge blocked")
		}
		for _, c := range objects(o, "candidates") {
			if index, ok := c["index"].(float64); ok && index != 0 {
				continue
			}
			for _, part := range objects(child(c, "content"), "parts") {
				if part["thought"] != true {
					p.text.WriteString(field(part, "text"))
				}
			}
			if finish := field(c, "finishReason"); finish != "" && finish != "FINISH_REASON_UNSPECIFIED" {
				p.done = true
				p.normal = finish == "STOP"
			}
			break
		}
	default:
		return errors.New("unsupported probe protocol")
	}
	return nil
}
func partsText(o object, key, kind string) string {
	var b strings.Builder
	for _, part := range objects(o, key) {
		if field(part, "type") == kind {
			b.WriteString(field(part, "text"))
		}
	}
	return b.String()
}
func (p *parser) responses(o object, stream bool) error {
	if stream {
		switch field(o, "type") {
		case "response.output_text.delta":
			p.text.WriteString(field(o, "delta"))
			return nil
		case "response.output_text.done":
			if p.text.Len() == 0 {
				p.text.WriteString(field(o, "text"))
			}
			return nil
		case "response.refusal.delta", "response.refusal.done", "response.failed", "response.incomplete":
			return errors.New("Responses challenge failed")
		case "response.completed":
			o = child(o, "response")
			p.metadata(o)
		case "response.created", "response.in_progress":
			p.metadata(child(o, "response"))
			return nil
		default:
			return nil
		}
	}
	var full strings.Builder
	for _, item := range objects(o, "output") {
		if field(item, "type") == "message" {
			for _, part := range objects(item, "content") {
				if field(part, "type") == "refusal" {
					return errors.New("challenge refused")
				}
			}
			full.WriteString(partsText(item, "content", "output_text"))
		}
	}
	if full.Len() > 0 {
		p.text.Reset()
		p.text.WriteString(full.String())
	} else if v := field(o, "output_text"); v != "" {
		p.text.Reset()
		p.text.WriteString(v)
	}
	p.normal = field(o, "status") == "completed" || (stream && field(o, "status") == "")
	p.done = true
	return nil
}
