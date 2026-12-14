package monitor

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/store"
	"github.com/Ljzd-PRO/sub2api-model-monitor/internal/sub2api"
	"github.com/robfig/cron/v3"
	"gopkg.in/yaml.v3"
)

type Config struct {
	InstanceID string `yaml:"instanceId"`
	Timezone   string `yaml:"timezone"`
	Sub2API    struct {
		BaseURL        string        `yaml:"baseUrl"`
		AdminKeyEnv    string        `yaml:"adminKeyEnv"`
		ProbeGroupID   int64         `yaml:"probeGroupId"`
		ProbeAPIKeyID  int64         `yaml:"probeApiKeyId"`
		ProbeAPIKeyEnv string        `yaml:"probeApiKeyEnv"`
		RouteSettle    time.Duration `yaml:"routeSettle"`
	} `yaml:"sub2api"`
	Storage struct {
		Path             string        `yaml:"path"`
		PrivateRetention time.Duration `yaml:"privateRetention"`
	} `yaml:"storage"`
	Reference struct {
		Directory       string        `yaml:"directory"`
		Digest          string        `yaml:"digest"`
		Source          string        `yaml:"source"`
		Cache           string        `yaml:"cache"`
		RefreshInterval time.Duration `yaml:"refreshInterval"`
	} `yaml:"reference"`
	Public struct {
		Listen         string           `yaml:"listen"`
		AllowedOrigins []string         `yaml:"allowedOrigins"`
		AccountIDs     []int64          `yaml:"accountIds"`
		Aliases        map[int64]string `yaml:"aliases"`
		HideModels     []string         `yaml:"hideModels"`
	} `yaml:"public"`
	// Accept existing deployment files during upgrades. The daily quota was removed.
	LegacyDailyRequestLimit *int          `yaml:"dailyRequestLimit"`
	RecheckMin              time.Duration `yaml:"recheckMin"`
	RecheckMax              time.Duration `yaml:"recheckMax"`
	Dispatch                struct {
		RandomizeAccounts  bool          `yaml:"randomizeAccounts"`
		AccountGapMin      time.Duration `yaml:"accountGapMin"`
		AccountGapMax      time.Duration `yaml:"accountGapMax"`
		SkipUnusedAccounts bool          `yaml:"skipUnusedAccounts"`
	} `yaml:"dispatch"`
	Jobs []Job `yaml:"jobs"`
}

type Job struct {
	Name     string `yaml:"name"`
	Accounts struct {
		IDs        []int64  `yaml:"ids"`
		Platforms  []string `yaml:"platforms"`
		Types      []string `yaml:"types"`
		GroupIDs   []int64  `yaml:"groupIds"`
		ExcludeIDs []int64  `yaml:"excludeIds"`
	} `yaml:"accounts"`
	Models   []Model  `yaml:"models"`
	Schedule Schedule `yaml:"schedule"`
}

type Model struct {
	RequestedModel string        `yaml:"requestedModel" json:"requestedModel"`
	ExpectedModels []string      `yaml:"expectedModels" json:"expectedModels"`
	Protocol       string        `yaml:"protocol" json:"protocol"`
	Effort         string        `yaml:"effort" json:"effort"`
	ServiceTier    string        `yaml:"serviceTier" json:"serviceTier"`
	Stream         *bool         `yaml:"stream" json:"-"`
	Timeout        time.Duration `yaml:"timeout" json:"timeout"`
	// The job schedule defines the persisted target identity. An interval
	// override only changes how the scheduler advances the existing target.
	Interval *time.Duration `yaml:"interval" json:"-"`
}

type Schedule struct {
	Interval time.Duration `yaml:"interval"`
	Cron     string        `yaml:"cron"`
	Jitter   time.Duration `yaml:"jitter"`
	parsed   cron.Schedule
}

type Target struct {
	store.Target
	Account  sub2api.Account
	Model    Model
	Schedule Schedule
}

func LoadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	cfg := &Config{Timezone: "Asia/Shanghai", RecheckMin: 5 * time.Minute, RecheckMax: 15 * time.Minute}
	cfg.Dispatch.RandomizeAccounts = true
	cfg.Dispatch.AccountGapMin = 5 * time.Minute
	cfg.Dispatch.AccountGapMax = 15 * time.Minute
	cfg.Dispatch.SkipUnusedAccounts = true
	cfg.Sub2API.AdminKeyEnv = "SUB2API_ADMIN_KEY"
	cfg.Sub2API.ProbeAPIKeyEnv = "SUB2API_PROBE_KEY"
	cfg.Sub2API.RouteSettle = 2 * time.Second
	cfg.Storage.Path = "/data/monitor.sqlite"
	cfg.Storage.PrivateRetention = 30 * 24 * time.Hour
	cfg.Reference.Source = "https://lm.ikale.io/data/"
	cfg.Reference.RefreshInterval = 24 * time.Hour
	cfg.Public.Listen = ":8090"
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("configuration must contain one YAML document")
	}
	if cfg.Reference.Cache == "" {
		cfg.Reference.Cache = filepath.Join(filepath.Dir(cfg.Storage.Path), "reference")
	}
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		return nil, fmt.Errorf("invalid timezone: %w", err)
	}
	base, err := url.Parse(cfg.Sub2API.BaseURL)
	if cfg.InstanceID == "" || len(cfg.Jobs) == 0 || cfg.Storage.Path == "" || cfg.Public.Listen == "" {
		return nil, errors.New("instanceId, jobs, storage.path and public.listen are required")
	}
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") ||
		cfg.Sub2API.ProbeGroupID <= 0 || cfg.Sub2API.ProbeAPIKeyID <= 0 {
		return nil, errors.New("invalid Sub2API URL or probe group/key ID")
	}
	if cfg.Sub2API.RouteSettle < 0 || cfg.Sub2API.RouteSettle > time.Minute {
		return nil, errors.New("sub2api.routeSettle must be between 0 and 1m")
	}
	if cfg.Dispatch.AccountGapMin < 0 || cfg.Dispatch.AccountGapMax < cfg.Dispatch.AccountGapMin {
		return nil, errors.New("dispatch account gap requires 0 <= accountGapMin <= accountGapMax")
	}
	if cfg.RecheckMin < time.Second || cfg.RecheckMax < cfg.RecheckMin ||
		cfg.RecheckMax > 24*time.Hour || cfg.Storage.PrivateRetention < 0 ||
		cfg.Reference.RefreshInterval < 0 {
		return nil, errors.New("invalid recheck window, retention or reference refresh interval")
	}
	names := map[string]bool{}
	for index := range cfg.Jobs {
		job := &cfg.Jobs[index]
		if job.Name == "" || names[job.Name] || len(job.Models) == 0 || len(job.Accounts.IDs)+len(job.Accounts.Platforms)+len(job.Accounts.Types)+len(job.Accounts.GroupIDs) == 0 {
			return nil, fmt.Errorf("job %d requires a unique name, models, and an account selector", index+1)
		}
		names[job.Name] = true
		if err := job.Schedule.parse(cfg.Timezone); err != nil {
			return nil, fmt.Errorf("job %s: %w", job.Name, err)
		}
		for i := range job.Models {
			model := &job.Models[i]
			if err := model.normalize(); err != nil {
				return nil, fmt.Errorf("job %s model %d: %w", job.Name, i+1, err)
			}
			if model.Interval != nil {
				schedule := model.schedule(job.Schedule)
				if err := schedule.parse(cfg.Timezone); err != nil {
					return nil, fmt.Errorf("job %s model %s interval: %w", job.Name, model.RequestedModel, err)
				}
			}
		}
	}
	return cfg, nil
}

func (m *Model) normalize() error {
	m.RequestedModel = strings.TrimSpace(m.RequestedModel)
	if m.RequestedModel == "" || len(m.RequestedModel) > 256 {
		return errors.New("requestedModel is required and must be at most 256 bytes")
	}
	if m.ExpectedModels == nil {
		m.ExpectedModels = []string{m.RequestedModel}
	}
	for _, expected := range m.ExpectedModels {
		if strings.TrimSpace(expected) == "" {
			return errors.New("expectedModels contains an empty ID")
		}
	}
	slices.Sort(m.ExpectedModels)
	m.ExpectedModels = slices.Compact(m.ExpectedModels)
	if m.Protocol != "" && !slices.Contains([]string{"responses", "chat_completions", "messages", "gemini"}, m.Protocol) {
		return errors.New("protocol must be responses, chat_completions, messages or gemini")
	}
	if m.Stream == nil {
		enabled := true
		m.Stream = &enabled
	}
	if m.Timeout == 0 {
		m.Timeout = 120 * time.Second
	}
	if m.Timeout < time.Second || m.Timeout > 10*time.Minute {
		return errors.New("timeout must be between 1s and 10m")
	}
	return nil
}

func (m Model) schedule(defaultSchedule Schedule) Schedule {
	if m.Interval == nil {
		return defaultSchedule
	}
	return Schedule{Interval: *m.Interval, Jitter: defaultSchedule.Jitter}
}

func (s *Schedule) parse(zone string) error {
	if (s.Interval == 0) == (s.Cron == "") || s.Interval < 0 || s.Jitter < 0 || s.Jitter > 24*time.Hour ||
		(s.Interval > 0 && (s.Interval < time.Minute || s.Jitter >= s.Interval)) {
		return errors.New("set exactly one of interval (at least 1m) or five-field cron; interval jitter must be shorter than the interval")
	}
	if s.Cron != "" {
		if len(strings.Fields(s.Cron)) != 5 {
			return errors.New("cron requires five fields")
		}
		parsed, err := cron.ParseStandard("CRON_TZ=" + zone + " " + s.Cron)
		if err != nil || parsed.Next(time.Now()).IsZero() {
			return errors.New("invalid or unsatisfiable cron expression")
		}
		s.parsed = parsed
	}
	return nil
}

func (s Schedule) next(base time.Time) time.Time {
	if s.parsed != nil {
		return s.parsed.Next(base)
	}
	return base.Add(s.Interval)
}

func (s Schedule) WindowEnd(base time.Time) time.Time {
	max := s.Jitter
	if next := s.next(base); !next.IsZero() && max >= next.Sub(base) {
		max = next.Sub(base) - time.Nanosecond
	}
	return base.Add(max)
}

func (s Schedule) jitter(base time.Time) time.Time {
	return base.Add(randomDelay(0, s.WindowEnd(base).Sub(base)))
}

func randomDelay(min, max time.Duration) time.Duration {
	if max <= min {
		return min
	}
	return min + rand.N(max-min+1)
}

func (c *Config) Resolve(accounts []sub2api.Account, now time.Time) ([]Target, error) {
	type key struct {
		id    int64
		model string
	}
	seen := map[key]bool{}
	targets := make([]Target, 0)
	for _, job := range c.Jobs {
		for _, account := range accounts {
			if !job.matches(account) {
				continue
			}
			for _, model := range job.Models {
				dedup := key{account.ID, model.RequestedModel}
				if seen[dedup] {
					return nil, fmt.Errorf("account %d and model %q match multiple jobs", account.ID, model.RequestedModel)
				}
				seen[dedup] = true
				if model.Protocol == "" {
					model.Protocol = platformProtocol(account.Platform)
				}
				schedule := model.schedule(job.Schedule)
				base := now
				if schedule.parsed != nil {
					base = schedule.next(now)
				}
				fingerprint, err := json.Marshal([]any{c.InstanceID, account.ID, account.Platform, account.Type, model, *model.Stream, job.Schedule, c.Timezone})
				if err != nil {
					return nil, err
				}
				targets = append(targets, Target{
					Target: store.Target{
						Key: fmt.Sprintf("%x", sha256.Sum256(fingerprint)), AccountID: account.ID,
						RequestedModel: model.RequestedModel, RequestedEffort: model.Effort, ExpectedModels: model.ExpectedModels,
						Published:   slices.Contains(c.Public.AccountIDs, account.ID) && !slices.Contains(c.Public.HideModels, model.RequestedModel),
						PublicAlias: c.Public.Aliases[account.ID], NextBase: base, NextAt: schedule.jitter(base),
					},
					Account: account, Model: model, Schedule: schedule,
				})
			}
		}
	}
	slices.SortFunc(targets, func(a, b Target) int {
		if a.AccountID < b.AccountID {
			return -1
		}
		if a.AccountID > b.AccountID {
			return 1
		}
		return strings.Compare(a.RequestedModel, b.RequestedModel)
	})
	return targets, nil
}

func (j Job) matches(account sub2api.Account) bool {
	return !slices.Contains(j.Accounts.ExcludeIDs, account.ID) &&
		(len(j.Accounts.IDs) == 0 || slices.Contains(j.Accounts.IDs, account.ID)) &&
		(len(j.Accounts.Platforms) == 0 || slices.Contains(j.Accounts.Platforms, account.Platform)) &&
		(len(j.Accounts.Types) == 0 || slices.Contains(j.Accounts.Types, account.Type)) &&
		(len(j.Accounts.GroupIDs) == 0 || slices.ContainsFunc(j.Accounts.GroupIDs, func(id int64) bool { return slices.Contains(account.GroupIDs, id) }))
}

func platformProtocol(platform string) string {
	switch platform {
	case "openai":
		return "responses"
	case "anthropic":
		return "messages"
	case "gemini":
		return "gemini"
	default:
		return "chat_completions"
	}
}

func Secret(name string) (string, error) {
	if name != "" {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value, nil
		}
		if path := os.Getenv(name + "_FILE"); path != "" {
			data, err := os.ReadFile(path)
			if err == nil && strings.TrimSpace(string(data)) != "" {
				return strings.TrimSpace(string(data)), nil
			}
		}
	}
	return "", fmt.Errorf("missing secret %q", name)
}
