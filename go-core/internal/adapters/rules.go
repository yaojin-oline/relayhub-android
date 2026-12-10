package adapters

import (
	"encoding/json"
	"os"
	"strings"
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
	Raw map[string]json.RawMessage
}

func EmptyRuleBook() *RuleBook {
	return &RuleBook{Raw: map[string]json.RawMessage{}}
}

func LoadRules(path string) (*RuleBook, error) {
	book := &RuleBook{Raw: map[string]json.RawMessage{}}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return book, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return book, nil
	}
	if err := json.Unmarshal(b, &book.Raw); err != nil {
		return nil, err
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
	for key, raw := range b.Raw {
		if strings.HasPrefix(key, "_") {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(key))
		if k == "" {
			continue
		}
		if domain == k || strings.HasSuffix(domain, "."+k) {
			var rule Rule
			if err := json.Unmarshal(raw, &rule); err != nil || !rule.Enabled {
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
	return `{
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
    "quota_per_unit": 500000,
    "price_mode": "ratio",
    "price_multiplier": 1,
    "login_extra": {},
    "headers": {},
    "note": "二改站点示例：启用后只覆盖这里声明的字段"
  }
}`
}
