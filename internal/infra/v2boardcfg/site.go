package conf

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Site is v2board's settings (config/v2board.php) by key.
type Site map[string]any

// LoadSite reads settings from config/v2board.php, or from a JSON object with
// the same keys when the PHP file is not plain data.
func LoadSite(phpFile, jsonFile string) (Site, error) {
	if jsonFile != "" {
		b, err := os.ReadFile(jsonFile)
		if err != nil {
			return nil, err
		}
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		var s Site
		if err := d.Decode(&s); err != nil {
			return nil, fmt.Errorf("%s: %w", jsonFile, err)
		}
		if s == nil {
			return nil, errors.New("legacy settings must be a JSON object")
		}
		if err := d.Decode(new(json.RawMessage)); err != io.EOF {
			return nil, errors.New("unexpected trailing data in legacy settings")
		}
		return s, nil
	}
	if phpFile == "" {
		return nil, errors.New("Legacy.V2Board.SettingsFile is required for the first import")
	}
	b, err := os.ReadFile(phpFile)
	if err != nil {
		return nil, err
	}
	m, err := ParsePHP(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w；可改用含相同配置键的 JSON 文件", phpFile, err)
	}
	return m, nil
}

// Has reports whether key is set to something other than null or "".
func (s Site) Has(key string) bool { return s.Str(key, "") != "" }

// Str is the setting as text; arrays are joined with commas.
func (s Site) Str(key, def string) string {
	switch v := s[key].(type) {
	case nil:
		return def
	case string:
		return v
	case bool:
		if v {
			return "1"
		}
		return "0"
	case map[string]any, []any:
		return strings.Join(s.List(key), ",")
	default:
		return fmt.Sprint(v)
	}
}

// Int is the setting as a whole number.
func (s Site) Int(key string, def int64) int64 {
	t := s.Str(key, "")
	if t == "" {
		return def
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
		return int64(f)
	}
	return def
}

// On is the setting as a switch.
func (s Site) On(key string) bool { return s.Int(key, 0) == 1 }

// List is an array setting in key order, or a comma separated text one.
func (s Site) List(key string) []string {
	var out []string
	switch v := s[key].(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			x, _ := strconv.Atoi(a)
			y, _ := strconv.Atoi(b)
			if x != y {
				return x - y
			}
			return strings.Compare(a, b)
		})
		for _, k := range keys {
			out = append(out, fmt.Sprint(v[k]))
		}
	case []any:
		for _, x := range v {
			out = append(out, fmt.Sprint(x))
		}
	case string:
		for _, x := range strings.Split(v, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
	}
	return out
}

// SubscribePath is v2board's subscription path with a leading slash.
func (s Site) SubscribePath() string {
	p := strings.TrimSpace(s.Str("subscribe_path", ""))
	if p == "" {
		p = "/api/v1/client/subscribe"
	}
	return "/" + strings.TrimLeft(p, "/")
}

// AppURL is the site's address without a trailing slash.
func (s Site) AppURL() string { return strings.TrimRight(strings.TrimSpace(s.Str("app_url", "")), "/") }
