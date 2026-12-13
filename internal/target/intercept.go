package target

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const MaxInterceptBody = 10 << 20

// Only '*' is a glob. '?' denotes a literal URL query delimiter.
type Intercept struct {
	Name         string
	URL          string
	ResourceType string
	Stage        string
	ReplaceFrom  string
	ReplaceTo    string
	Regex        bool
	Body         []byte
	BodyFile     string
	ContentType  string
	Sandbox      string
}

func (r Intercept) Pattern() (*regexp.Regexp, error) {
	if len(r.URL) > 2048 || strings.ContainsAny(r.URL, "\\# \r\n\t") || (!strings.HasPrefix(r.URL, "http://") && !strings.HasPrefix(r.URL, "https://")) {
		return nil, fmt.Errorf("invalid URL glob %q", r.URL)
	}
	u, e := url.Parse(strings.Replace(r.URL, ":*/", ":8080/", 1))
	if e != nil || u.User != nil || u.Hostname() == "" || u.Path == "" ||
		strings.Contains(strings.TrimPrefix(u.Hostname(), "*."), "*") || u.Hostname() == "*." || strings.Count(r.URL, "*") > 16 {
		return nil, fmt.Errorf("expected a scoped absolute HTTP(S) URL glob, got %q", r.URL)
	}
	if host := strings.TrimPrefix(u.Hostname(), "*."); strings.Trim(host, ".") == "" || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return nil, fmt.Errorf("invalid hostname %q", host)
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("empty port")
	}
	if s := u.Port(); s != "" {
		if port, err := strconv.Atoi(s); err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid port %q", s)
		}
	}
	authority, path, _ := strings.Cut(strings.TrimPrefix(r.URL, u.Scheme+"://"), "/")
	host := regexp.QuoteMeta(authority)
	host = strings.Replace(host, "\\*\\.", "(?:[A-Za-z0-9_-]+\\.)+", 1)
	host = strings.Replace(host, ":\\*", ":[0-9]{1,5}", 1)
	glob := u.Scheme + "://" + host + "/" + strings.ReplaceAll(regexp.QuoteMeta(path), "\\*", ".*")
	pattern, err := regexp.Compile("^" + glob + "$")
	if err != nil {
		return nil, err
	}
	switch r.ResourceType {
	case "Document", "Stylesheet", "Image", "Media", "Font", "Script", "TextTrack", "XHR", "Fetch", "Prefetch", "EventSource", "Manifest", "SignedExchange", "Ping", "CSPViolationReport", "Preflight", "Other":
	default:
		return nil, fmt.Errorf("invalid resource_type %q", r.ResourceType)
	}
	if strings.ContainsFunc(r.ContentType, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return nil, fmt.Errorf("invalid content_type")
	}
	return pattern, nil
}

func (r Intercept) Compile() (pattern, replacement *regexp.Regexp, err error) {
	pattern, err = r.Pattern()
	if err != nil {
		return nil, nil, err
	}
	switch r.Stage {
	case "Request":
		if r.ReplaceFrom != "" || r.ReplaceTo != "" || r.Regex || len(r.Body) > MaxInterceptBody {
			return nil, nil, fmt.Errorf("invalid request mock")
		}
		if r.Sandbox != "" && r.Sandbox != "time" {
			return nil, nil, fmt.Errorf("unknown sandbox %q", r.Sandbox)
		}
		if (r.Body != nil || r.BodyFile != "") == (r.Sandbox != "") {
			return nil, nil, fmt.Errorf("request requires one body, body_file or sandbox")
		}
	case "Response":
		if r.Body != nil || r.BodyFile != "" || r.Sandbox != "" || r.ReplaceFrom == "" {
			return nil, nil, fmt.Errorf("response requires nonempty replace_from and no mock body")
		}
		if r.Regex {
			if len(r.ReplaceFrom) > 1024 {
				return nil, nil, fmt.Errorf("regular expression exceeds 1024 bytes")
			}
			replacement, err = regexp.Compile(r.ReplaceFrom)
			if err != nil {
				return nil, nil, err
			}
			if replacement.MatchString("") {
				return nil, nil, fmt.Errorf("regular expression matches empty text")
			}
		}
	default:
		return nil, nil, fmt.Errorf("stage must be Request or Response")
	}
	return pattern, replacement, nil
}
