package stacks

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/deranjer/vigara/internal/stack"
	"gopkg.in/yaml.v3"
)

// LaunchFields is the entire metadata allowlist shared with dashboard clients.
// Never embed a database record or the original labels in a response.
type LaunchFields struct {
	Name        string   `json:"name"`
	URL         string   `json:"url" format:"uri"`
	Icon        string   `json:"icon,omitempty"`
	Description string   `json:"description,omitempty"`
	Categories  []string `json:"categories"`
	WidgetType  string   `json:"widgetType,omitempty"`
}

var catalogSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,79}$`)
var composeKey = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
var secretPath = regexp.MustCompile(`(?i)(^|/)(api[-_]?key|auth|password|passwd|secret|token|access[-_]?token|session|bearer|signature|invite|reset|webhooks?)(/|$)|[a-zA-Z0-9_-]{32,}`)
var launchPath = regexp.MustCompile(`^[a-zA-Z0-9_./~!-]*$`)

func plainText(s string, limit int) bool {
	return len(s) <= limit && !strings.ContainsAny(s, "$<>{}") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Dashboard links are shared. Accept simple paths and hash routes, never
// query strings, userinfo, encoded delimiters, or credential-shaped segments.
func safeLaunchURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !plainText(raw, 2048) || strings.ContainsAny(raw, " \\?%") || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return false
		}
	}
	for _, part := range []string{u.Path, u.Fragment} {
		if !launchPath.MatchString(part) || secretPath.MatchString(part) {
			return false
		}
	}
	return true
}

func (f *LaunchFields) validate() []string {
	problems := []string{}
	f.Name = strings.TrimSpace(f.Name)
	f.URL = strings.TrimSpace(f.URL)
	if f.Name == "" || !plainText(f.Name, 120) {
		f.Name = ""
		problems = append(problems, "Enter a plain display name.")
	}
	if !safeLaunchURL(f.URL) {
		f.URL = ""
		problems = append(problems, "Enter an absolute HTTP(S) URL without credentials, queries, variables or secret paths.")
	}
	if !plainText(f.Description, 500) {
		f.Description = ""
		problems = append(problems, "Enter a plain description of up to 500 bytes.")
	}
	if f.Icon != "" && !catalogSlug.MatchString(f.Icon) {
		f.Icon = ""
		problems = append(problems, "Choose a catalog icon slug.")
	}
	if f.WidgetType != "" && !catalogSlug.MatchString(f.WidgetType) {
		f.WidgetType = ""
		problems = append(problems, "Enter a widget type slug.")
	}
	if f.Categories == nil {
		f.Categories = []string{}
	}
	for i, c := range f.Categories {
		c = strings.TrimSpace(c)
		if len(f.Categories) > 20 || c == "" || !plainText(c, 80) {
			f.Categories = []string{}
			problems = append(problems, "Check the category names.")
			break
		}
		f.Categories[i] = c
	}
	return problems
}

type candidate struct {
	LaunchFields
	ComposeService string   `json:"composeService"`
	Errors         []string `json:"errors"`
}
type serviceScan struct {
	StackID    string      `json:"stackId"`
	Keys       []string    `json:"keys"`
	Candidates []candidate `json:"candidates"`
	Warning    string      `json:"warning,omitempty"`
}

// Compose treats labels as a mapping across files, including KEY=value lists.
// Do not expand variables, load env files, evaluate extensions or follow
// aliases that could transfer a private value into a public field.
func scanHomepage(s stack.Snapshot) serviceScan {
	result := serviceScan{StackID: s.ID, Keys: []string{}, Candidates: []candidate{}}
	m, err := stack.Validate(s)
	if err != nil {
		result.Warning = "Check the saved stack manifest and Compose files."
		return result
	}
	all := map[string]map[string]string{}
	unsafe := map[string]bool{}
	for _, file := range m.Compose.Files {
		var root yaml.Node
		if yaml.Unmarshal([]byte(s.Files[file]), &root) != nil || len(root.Content) != 1 {
			result.Warning = "Check the saved Compose file."
			return result
		}
		doc := root.Content[0]
		if unsupportedMapping(doc) || mappingValue(doc, "include") != nil {
			result.Warning = "Review includes or YAML merges manually."
			return result
		}
		services := mappingValue(doc, "services")
		if services == nil {
			continue
		}
		if unsupportedMapping(services) {
			result.Warning = "Review the Compose services mapping manually."
			return result
		}
		for i := 0; i < len(services.Content); i += 2 {
			key, service := services.Content[i], services.Content[i+1]
			if key.Kind != yaml.ScalarNode || !composeKey.MatchString(key.Value) {
				result.Warning = "Check the saved service names."
				continue
			}
			name := key.Value
			if all[name] == nil {
				all[name] = map[string]string{}
				result.Keys = append(result.Keys, name)
			}
			if unsupportedMapping(service) || mappingValue(service, "extends") != nil || mappingValue(service, "label_file") != nil || !mergeHomepageLabels(all[name], mappingValue(service, "labels")) {
				unsafe[name] = true
			}
		}
	}
	slices.Sort(result.Keys)
	for _, key := range result.Keys {
		labels := all[key]
		if unsafe[key] {
			result.Candidates = append(result.Candidates, candidate{ComposeService: key, LaunchFields: LaunchFields{Categories: []string{}}, Errors: []string{"Review aliases, merges or unsupported labels and enter this service manually."}})
			continue
		}
		if len(labels) == 0 {
			continue
		}
		f := LaunchFields{Name: labels["homepage.name"], URL: labels["homepage.href"], Icon: iconSlug(labels["homepage.icon"]), Description: labels["homepage.description"], WidgetType: labels["homepage.widget.type"]}
		if group := labels["homepage.group"]; group != "" {
			f.Categories = []string{group}
		}
		problems := f.validate()
		result.Candidates = append(result.Candidates, candidate{LaunchFields: f, ComposeService: key, Errors: problems})
	}
	return result
}

func unsupportedMapping(n *yaml.Node) bool {
	if n.Kind != yaml.MappingNode || n.ShortTag() != "!!map" {
		return true
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Kind != yaml.ScalarNode || n.Content[i].ShortTag() == "!!merge" {
			return true
		}
	}
	return false
}
func mappingValue(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
func mergeHomepageLabels(out map[string]string, n *yaml.Node) bool {
	if n == nil {
		return true
	}
	if n.ShortTag() != "!!seq" && unsupportedMapping(n) {
		return false
	}
	for i := 0; i < len(n.Content); i++ {
		k := n.Content[i]
		if k.Kind != yaml.ScalarNode || k.Anchor != "" {
			return false
		}
		key, value, _ := strings.Cut(k.Value, "=")
		if n.Kind == yaml.MappingNode {
			key = k.Value
			i++
		}
		if strings.Contains(key, "$") {
			return false
		}
		switch key {
		case "homepage.name", "homepage.href", "homepage.icon", "homepage.description", "homepage.group", "homepage.widget.type":
			if n.Kind == yaml.MappingNode {
				v := n.Content[i]
				if v.Kind != yaml.ScalarNode || v.Anchor != "" || v.ShortTag() != "!!str" {
					return false
				}
				value = v.Value
			}
			out[key] = value
		}
	}
	return true
}
func iconSlug(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, ext := range []string{".png", ".svg", ".webp", ".jpg"} {
		if strings.HasSuffix(value, ext) {
			return strings.TrimSuffix(value, ext)
		}
	}
	return value
}
