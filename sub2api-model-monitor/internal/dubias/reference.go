package dubias

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/klauspost/compress/zstd"
)

const detectorFile = "shared_detector.bin"
const maxDetectorBytes = 64 << 20
const maxCompressedBytes = 32 << 20

type Reference struct {
	Digest, BuiltAt string
	Models          map[string]string
	detector        *lmfpd.Detector
}

func (r *Reference) Score(samples []Sample) (*lmfpd.Analysis, error) {
	if len(samples) != 3 {
		return nil, errors.New("strict scoring requires three samples")
	}
	outputs := make([]lmfpd.Output, len(samples))
	for i, s := range samples {
		if s.ExpectedCount <= 0 || s.Count < minimumCount(s.ExpectedCount) {
			return nil, errors.New("incomplete challenge output")
		}
		outputs[i] = lmfpd.Output{Text: s.Text, ExpectedCount: s.ExpectedCount}
	}
	return r.detector.Analyze(outputs, true)
}

type manifest struct {
	BuiltAt string `json:"built_at"`
	Models  []struct {
		ID     string `json:"id"`
		Family string `json:"family"`
	} `json:"models"`
	Schema         string `json:"schema"`
	DetectorSchema string `json:"detector_schema"`
	Files          map[string]struct {
		Parts  []string `json:"parts"`
		Digest string   `json:"sha256"`
		Bytes  int      `json:"bytes"`
	} `json:"files"`
}

func validDigest(v string) bool {
	b, err := hex.DecodeString(v)
	return err == nil && len(b) == sha256.Size
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("reference data exceeds size limit")
	}
	return b, nil
}
func limitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, limit)
}
func digestOf(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Load reads a local Dubias data directory. The optional digest pins the
// uncompressed shared_detector.bin. SDK Load checks that its bank matches.
func Load(ctx context.Context, dir, digest string) (*Reference, error) {
	bin, err := limitedFile(filepath.Join(dir, detectorFile), maxDetectorBytes)
	if err != nil {
		return nil, err
	}
	actual := digestOf(bin)
	if digest != "" && !strings.EqualFold(actual, digest) {
		return nil, errors.New("reference digest mismatch")
	}
	bank, err := limitedFile(filepath.Join(dir, "unified_bank.json"), maxDetectorBytes)
	if err != nil {
		return nil, err
	}
	var meta manifest
	if err = json.Unmarshal(bank, &meta); err != nil {
		return nil, err
	}
	models := make(map[string]string, len(meta.Models))
	for _, m := range meta.Models {
		if m.ID == "" || m.Family == "" || models[m.ID] != "" {
			return nil, errors.New("invalid reference model catalog")
		}
		models[m.ID] = m.Family
	}
	if len(models) == 0 {
		return nil, errors.New("empty reference model catalog")
	}
	d, err := lmfpd.Load(ctx, lmfpd.LoadOptions{Sources: []string{dir}})
	if err != nil {
		return nil, err
	}
	return &Reference{Digest: actual, BuiltAt: d.BuiltAt(), Models: models, detector: d}, nil
}

var chunkName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*\.zst$`)

func fetch(ctx context.Context, c *http.Client, endpoint string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid reference URL")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("reference server unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("reference HTTP %d", resp.StatusCode)
	}
	return readLimited(resp.Body, limit)
}

// Refresh verifies the compressed size, uncompressed hash and SDK compatibility
// before making the directory visible. Each running round keeps its Reference.
func Refresh(ctx context.Context, client *http.Client, source, root, expectedDigest string) (*Reference, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid reference source")
	}
	base := strings.TrimRight(source, "/") + "/"
	c := noRedirect(client)
	raw, err := fetch(ctx, c, base+"bundle.json", 1<<20)
	if err != nil {
		return nil, err
	}
	var meta manifest
	if err = json.Unmarshal(raw, &meta); err != nil {
		return nil, errors.New("invalid reference manifest")
	}
	file := meta.Files[detectorFile]
	if meta.Schema != "lmfpd-data-v1" || meta.DetectorSchema != "shared-detector-v2" || !validDigest(file.Digest) || file.Bytes < 1 || file.Bytes > maxCompressedBytes || len(file.Parts) < 1 || len(file.Parts) > 64 {
		return nil, errors.New("unsupported reference manifest")
	}
	digest := strings.ToLower(file.Digest)
	if expectedDigest != "" && !strings.EqualFold(digest, expectedDigest) {
		return nil, errors.New("reference digest differs from configured pin")
	}
	dest := filepath.Join(root, digest)
	if _, err := os.Stat(dest); err == nil {
		return Load(ctx, dest, digest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var compressed bytes.Buffer
	for _, part := range file.Parts {
		if len(part) > 256 || !chunkName.MatchString(part) {
			return nil, errors.New("invalid reference chunk name")
		}
		chunk, err := fetch(ctx, c, base+"chunks/"+part, int64(file.Bytes-compressed.Len()))
		if err != nil {
			return nil, err
		}
		compressed.Write(chunk)
	}
	if compressed.Len() != file.Bytes {
		return nil, errors.New("incomplete reference download")
	}
	decoder, err := zstd.NewReader(&compressed, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxDetectorBytes))
	if err != nil {
		return nil, err
	}
	bin, err := readLimited(decoder, maxDetectorBytes)
	decoder.Close()
	if err != nil {
		return nil, err
	}
	if digestOf(bin) != digest {
		return nil, errors.New("reference payload digest mismatch")
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(root, ".fetch-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err = os.WriteFile(filepath.Join(stage, detectorFile), bin, 0600); err != nil {
		return nil, err
	}
	// The official bundle includes the compact fields that SDK local loading reads.
	if err = os.WriteFile(filepath.Join(stage, "unified_bank.json"), raw, 0600); err != nil {
		return nil, err
	}
	r, err := Load(ctx, stage, digest)
	if err != nil {
		return nil, err
	}
	if err = os.Rename(stage, dest); err != nil {
		if existing, loadErr := Load(ctx, dest, digest); loadErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return r, nil
}
