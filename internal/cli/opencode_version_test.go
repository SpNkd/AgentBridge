package cli

import "testing"

func TestParseOpenCodeMajor(t *testing.T) {
	tests := []struct {
		version string
		want    int
	}{
		{version: "opencode v2.4.2", want: 2},
		{version: "v1.18.18", want: 1},
		{version: "2.4.2", want: 2},
		{version: "OpenCode version 2.4.2", want: 2},
	}
	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			got, err := parseOpenCodeMajor(test.version)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("parseOpenCodeMajor(%q) = %d, want %d", test.version, got, test.want)
			}
		})
	}
	if _, err := parseOpenCodeMajor("OpenCode dev build"); err == nil {
		t.Fatal("expected an error for output without a semantic version")
	}
}
