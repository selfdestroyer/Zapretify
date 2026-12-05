package tgproxy

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"

	"zapretify/core/config"
)

const localCloudflareRoutesFile = "telegram-routes.local.txt"

// CloudflareDomains combines configured domains with the optional local route file.
func CloudflareDomains(appDir string, configured []string) []string {
	domains := appendUniqueDomains(nil, configured...)
	file, err := os.Open(filepath.Join(appDir, localCloudflareRoutesFile))
	if err != nil {
		return domains
	}
	defer file.Close()

	scanner := bufio.NewScanner(io.LimitReader(file, 64*1024))
	for scanner.Scan() {
		domain := normalizeCFProxyDomain(scanner.Text())
		if config.ValidateDomain(domain) == nil {
			domains = appendUniqueDomains(domains, domain)
		}
	}
	return domains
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
