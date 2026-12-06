package interpret

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// The page decides some of the same things from its own copy of a list: which providers are public clouds
// (the kind of site a cluster gets), and where cloud regions are (where to put it on the map). These tests read
// the page's source so the two copies cannot drift apart unnoticed.

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../../" + path)
	if err != nil {
		t.Skipf("the page's source is not here (%v): nothing to compare against", err)
	}
	return string(b)
}

var quoted = regexp.MustCompile(`'([^']+)'`)

func TestThePageCallsTheSameProvidersPublicClouds(t *testing.T) {
	src := readRepoFile(t, "src/lib/places.ts")
	m := regexp.MustCompile(`(?s)export const PUBLIC_CLOUDS[^=]*=\s*\[(.*?)\]`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("src/lib/places.ts no longer declares PUBLIC_CLOUDS; keep the list there, or change this test with it")
	}
	var page []string
	for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
		page = append(page, q[1])
	}
	if !slices.Equal(page, publicClouds) {
		t.Errorf("the page's PUBLIC_CLOUDS = %q, the server's publicClouds = %q: keep them the same, in the same order", page, publicClouds)
	}
}

func TestEveryRegionThePageKnowsIsOneTheServerRecognises(t *testing.T) {
	src := readRepoFile(t, "src/data/cloud-regions.ts")
	// The page's provider keys, and the providers whose region names guessCloudFromRegion knows.
	names := map[string]string{"aws": "AWS", "gcp": "Google Cloud", "azure": "Azure", "digitalocean": "DigitalOcean", "hetzner": "Hetzner Cloud"}
	tables := regexp.MustCompile(`(?s)table\('([a-z]+)', \[(.*?)\]\),`).FindAllStringSubmatch(src, -1)
	if len(tables) == 0 {
		t.Fatal("no region tables found in src/data/cloud-regions.ts")
	}
	codes := regexp.MustCompile(`\['([a-z0-9-]+)',`)
	checked := 0
	for _, tb := range tables {
		want, ok := names[tb[1]]
		if !ok {
			continue // OVHcloud and Scaleway: their codes are too generic to guess a cloud from (see cloudRegionNames)
		}
		for _, c := range codes.FindAllStringSubmatch(tb[2], -1) {
			checked++
			if got := cloudRegionOf(c[1]); got != want {
				t.Errorf("region %q is %s's in the page's table, but the server reads it as %q", c[1], want, got)
			}
		}
	}
	if checked < 50 {
		t.Errorf("only %d regions checked: the table's layout probably changed and this test no longer reads it", checked)
	}
}
