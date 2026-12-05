package tgproxy

import "strings"

const defaultCFProxyDomain = "pclead.co.uk"

// CloudflareDomains returns the built-in route and the user's configured alternatives.
func CloudflareDomains(configured []string) []string {
	return appendUniqueDomains([]string{defaultCFProxyDomain}, configured...)
}

func normalizeCFProxyDomain(raw string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(raw), "."))
}

func appendUniqueDomains(dst []string, domains ...string) []string {
	for _, domain := range domains {
		normalized := normalizeCFProxyDomain(domain)
		if normalized == "" {
			continue
		}
		duplicate := false
		for _, existing := range dst {
			if existing == normalized {
				duplicate = true
				break
			}
		}
		if !duplicate {
			dst = append(dst, normalized)
		}
	}
	return dst
}
