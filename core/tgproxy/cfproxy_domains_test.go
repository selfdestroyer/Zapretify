package tgproxy

import (
	"reflect"
	"strings"
	"testing"
)

func TestCloudflareDomainsUsesBuiltInRoute(t *testing.T) {
	if got := CloudflareDomains(nil); !reflect.DeepEqual(got, []string{defaultCFProxyDomain}) {
		t.Fatal("a fresh installation must have the built-in route")
	}
	configured := []string{strings.ToUpper(defaultCFProxyDomain), "example.org", "EXAMPLE.ORG"}
	want := []string{defaultCFProxyDomain, "example.org"}
	if got := CloudflareDomains(configured); !reflect.DeepEqual(got, want) {
		t.Fatal("configured alternatives must be added without duplicates")
	}
}
