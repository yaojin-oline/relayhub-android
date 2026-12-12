package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	LatestVersion          string                     `json:"latest_version"`
	MinVersion             string                     `json:"min_version"`
	UpdateURL              string                     `json:"update_url"`
	TelemetryIntervalHours int                        `json:"telemetry_interval_hours"`
	DomainRulesVersion     int                        `json:"domain_rules_version"`
	DomainRules            map[string]json.RawMessage `json:"domain_rules"`
	Notice                 any                        `json:"notice"`
}

func DefaultConfig() Config {
	return Config{LatestVersion: "1.0.0", MinVersion: "1.0.0", TelemetryIntervalHours: 6, DomainRulesVersion: 1, DomainRules: map[string]json.RawMessage{}}
}
func FetchConfig(ctx context.Context, endpoint string) (Config, error) {
	c := DefaultConfig()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/v1/config", nil)
	if e != nil {
		return c, e
	}
	cl := http.Client{Timeout: 5 * time.Second}
	resp, e := cl.Do(req)
	if e != nil {
		return c, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c, fmt.Errorf("config: %s", resp.Status)
	}
	if e = json.NewDecoder(resp.Body).Decode(&c); e != nil {
		return c, e
	}
	if c.TelemetryIntervalHours < 1 || c.TelemetryIntervalHours > 168 {
		c.TelemetryIntervalHours = 6
	}
	if c.DomainRules == nil {
		c.DomainRules = map[string]json.RawMessage{}
	}
	return c, nil
}
func MergeDomainRules(local, remote map[string]json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range local {
		out[k] = v
	}
	for k, v := range remote {
		out[k] = v
	}
	return out
}
func SaveMergedRules(dataDir string, remote map[string]json.RawMessage) error {
	p := filepath.Join(dataDir, "domain_rules.json")
	raw, err := os.ReadFile(p)
	local := map[string]json.RawMessage{}
	if err == nil {
		_ = json.Unmarshal(raw, &local)
	}
	merged, err := json.MarshalIndent(MergeDomainRules(local, remote), "", "  ")
	if err != nil {
		return err
	}
	if err == nil {
		if old, e := os.ReadFile(p); e == nil {
			_ = os.WriteFile(p+".bak", old, 0644)
		}
	}
	return os.WriteFile(p, merged, 0644)
}
func CompareVersion(a, b string) int {
	pa, pb := parseVersion(a), parseVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}
func parseVersion(s string) [3]int {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var a, b, c int
	_, _ = fmt.Sscanf(s, "%d.%d.%d", &a, &b, &c)
	return [3]int{a, b, c}
}
