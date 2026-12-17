package git

import (
	"strings"
	"unicode"
)

func safeRefArg(name string) (string, bool) {
	if name == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, "-") {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return name, true
}

func safeRevisionEndpoint(endpoint string) (string, bool) {
	if endpoint == "" || strings.TrimSpace(endpoint) != endpoint {
		return "", false
	}
	cut := strings.IndexAny(endpoint, "~^")
	base, suffix := endpoint, ""
	if cut >= 0 {
		base, suffix = endpoint[:cut], endpoint[cut:]
	}
	if base == "" || strings.HasPrefix(base, ".") || strings.Contains(base, "..") {
		return "", false
	}
	if _, ok := safeRefArg(base); !ok {
		return "", false
	}
	for suffix != "" {
		marker := suffix[0]
		if marker != '~' && marker != '^' {
			return "", false
		}
		suffix = suffix[1:]
		digits := 0
		for len(suffix) > 0 && suffix[0] >= '0' && suffix[0] <= '9' {
			digits++
			suffix = suffix[1:]
		}
		if marker == '~' && digits == 0 {
			return "", false
		}
		if suffix != "" && suffix[0] != '~' && suffix[0] != '^' {
			return "", false
		}
	}
	return endpoint, true
}

func safeRevisionRange(revision string) (string, bool) {
	if revision == "" || strings.TrimSpace(revision) != revision || strings.HasPrefix(revision, "-") {
		return "", false
	}
	sep := ""
	if strings.Contains(revision, "...") {
		sep = "..."
	} else if strings.Contains(revision, "..") {
		sep = ".."
	}
	if sep == "" {
		return safeRevisionEndpoint(revision)
	}
	parts := strings.Split(revision, sep)
	if len(parts) != 2 {
		return "", false
	}
	if _, ok := safeRevisionEndpoint(parts[0]); !ok {
		return "", false
	}
	if _, ok := safeRevisionEndpoint(parts[1]); !ok {
		return "", false
	}
	return revision, true
}
