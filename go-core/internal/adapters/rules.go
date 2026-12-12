package adapters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"relayhub/internal/model"
)

type Rule struct {
	Enabled         bool              `json:"enabled"`
	Adapter         string            `json:"adapter"`
	LoginPath       string            `json:"login_path"`
	SelfPath        string            `json:"self_path"`
	PricingPath     string            `json:"pricing_path"`
	LogsPath        string            `json:"logs_path"`
	StatPath        string            `json:"stat_path"`
	CheckinPath     string            `json:"checkin_path"`
	CheckinDoPath   string            `json:"checkin_do_path"`
	PasswordPath    string            `json:"password_path"`
	LoginMethod     string            `json:"login_method"`
	CheckinMethod   string            `json:"checkin_method"`
	PasswordMethod  string            `json:"password_method"`
	QuotaPerUnit    float64           `json:"quota_per_unit"`
	PriceMode       string            `json:"price_mode"`
	PriceMultiplier float64           `json:"price_multiplier"`
	Headers         map[string]string `json:"headers"`
	LoginExtra      map[string]any    `json:"login_extra"`
	Note            string            `json:"note"`
}

type RuleBook struct {
	rules map[string]Rule
}

func EmptyRuleBook() *RuleBook {
	return &RuleBook{rules: map[string]Rule{}}
}

func LoadRules(path string) (*RuleBook, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return EmptyRuleBook(), nil
		}
		return nil, err
	}
	return ParseRules(b)
}

// ParseRules validates every rule before any can become active. Metadata keys
// beginning with an underscore are intentionally exempt from the rule schema.
func ParseRules(data []byte) (*RuleBook, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errors.New("规则必须为 JSON 对象")
	}
	book := EmptyRuleBook()
	for domain, value := range raw {
		if strings.HasPrefix(domain, "_") {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(domain))
		if key == "" {
			return nil, errors.New("规则域名不能为空")
		}
		if _, exists := book.rules[key]; exists {
			return nil, fmt.Errorf("重复规则域名 %q", key)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(value, &fields); err != nil {
			return nil, fmt.Errorf("规则 %q: %w", domain, err)
		}
		if fields == nil {
			return nil, fmt.Errorf("规则 %q 必须为对象", domain)
		}
		for field, v := range fields {
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return nil, fmt.Errorf("规则 %q 的字段 %q 不能为 null", domain, field)
			}
		}
		var rule Rule
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&rule); err != nil {
			return nil, fmt.Errorf("规则 %q: %w", domain, err)
		}
		book.rules[key] = rule
	}
	return book, nil
}

func (b *RuleBook) Match(domain string) Rule {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if b == nil || domain == "" {
		return Rule{}
	}
	best := Rule{}
	bestLen := -1
	for key, rule := range b.rules {
		if strings.HasPrefix(key, "_") {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(key))
		if k == "" {
			continue
		}
		if domain == k || strings.HasSuffix(domain, "."+k) {
			if !rule.Enabled {
				continue
			}
			if len(k) > bestLen {
				best = rule
				bestLen = len(k)
			}
		}
	}
	return best
}

func DefaultRulesJSON() string {
	return fmt.Sprintf(`{
  "_comment": "按域名覆盖站点接口规则。键为域名（支持后缀匹配），enabled=true 时才生效。",
  "example-relay.com": {
    "enabled": false,
    "adapter": "newapi",
    "login_path": "/api/user/login",
    "self_path": "/api/user/self",
    "pricing_path": "/api/pricing",
    "logs_path": "/api/log/self",
    "stat_path": "/api/log/self/stat",
    "checkin_path": "/api/user/checkin",
    "checkin_do_path": "/api/user/checkin",
    "password_path": "/api/user/self",
    "quota_per_unit": %d,
    "price_mode": "ratio",
    "price_multiplier": 1,
    "login_extra": {},
    "headers": {},
    "note": "二改站点示例：启用后只覆盖这里声明的字段"
  }
}`, model.DefaultQuotaPerUnit)
}
