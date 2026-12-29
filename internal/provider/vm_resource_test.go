package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"20": 20 * gib, "20G": 20 * gib, "20GB": 20 * gib, "20gib": 20 * gib, "25GB": 26843545600,
		"512MB": 512 * mib, "1TB": tib, "8 GB": 8 * gib, "1.5GB": 3 * gib / 2,
	} {
		got, ok := parseSize(in)
		if !ok || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "GB", "20PB", "-1"} {
		if _, ok := parseSize(in); ok {
			t.Errorf("parseSize(%q) should fail", in)
		}
	}
}

func TestSizeValue(t *testing.T) {
	if got := sizeValue(types.StringNull(), 26843545600).ValueString(); got != "25GB" {
		t.Errorf("import: %q", got)
	}
	if got := sizeValue(types.StringValue("25G"), 26843545600).ValueString(); got != "25G" {
		t.Errorf("same size: %q", got)
	}
	if got := sizeValue(types.StringValue("20GB"), 26843545600).ValueString(); got != "25GB" {
		t.Errorf("grown outside Terraform: %q", got)
	}
	if got := sizeValue(types.StringUnknown(), 0); !got.IsNull() {
		t.Errorf("unreported: %v", got)
	}
	if got := formatSize(512 * mib); got != "512MB" {
		t.Errorf("formatSize: %q", got)
	}
}

func TestSameImage(t *testing.T) {
	for _, p := range [][2]string{
		{"boldsoftware/exeuntu", "docker.io/boldsoftware/exeuntu:latest"},
		{"ubuntu:22.04", "docker.io/library/ubuntu:22.04"},
		{"ubuntu", "ubuntu:latest"},
	} {
		if !sameImage(p[0], p[1]) {
			t.Errorf("%q and %q should be the same image", p[0], p[1])
		}
	}
	for _, p := range [][2]string{
		{"ubuntu:22.04", "ubuntu:24.04"},
		{"ghcr.io/x/y", "x/y"},
	} {
		if sameImage(p[0], p[1]) {
			t.Errorf("%q and %q should differ", p[0], p[1])
		}
	}
}

func TestVMIntegrationNames(t *testing.T) {
	list, err := parseIntegrationList([]byte(dev01IntegrationsFixture))
	if err != nil {
		t.Fatal(err)
	}
	got := vmIntegrationNames(list, "mcslim-dev01")
	if len(got) != 1 || got[0] != "tailscale-wif" {
		t.Errorf("got %v, want [tailscale-wif] (tag attachments don't count)", got)
	}
	if got := vmIntegrationNames(list, "other"); got == nil || len(got) != 0 {
		t.Errorf("got %v, want empty", got)
	}
}

func TestSplitCommandRoundTripsShellQuote(t *testing.T) {
	words := splitCommand(`integrations edit x --comment='it'\''s managed' --readonly=false`)
	want := []string{"integrations", "edit", "x", "--comment=it's managed", "--readonly=false"}
	if len(words) != len(want) {
		t.Fatalf("got %q", words)
	}
	for i := range want {
		if words[i] != want[i] {
			t.Errorf("word %d = %q, want %q", i, words[i], want[i])
		}
	}
}
