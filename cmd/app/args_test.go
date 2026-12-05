package main

import "testing"

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    launchOptions
		wantErr bool
	}{
		{name: "plain startup"},
		{name: "open", args: []string{"--open", "my archive.7z"}, want: launchOptions{archive: "my archive.7z"}},
		{name: "extract", args: []string{"--extract-to", `C:\My Archive`, "中文.7z"}, want: launchOptions{extractDir: `C:\My Archive`, archive: "中文.7z"}},
		{name: "missing archive", args: []string{"--open"}, wantErr: true},
		{name: "empty archive", args: []string{"--open", ""}, wantErr: true},
		{name: "missing extract operand", args: []string{"--extract-to", "output"}, wantErr: true},
		{name: "empty directory", args: []string{"--extract-to", "", "archive.7z"}, wantErr: true},
		{name: "empty extract archive", args: []string{"--extract-to", "output", ""}, wantErr: true},
		{name: "multiple options", args: []string{"--open", "a.7z", "--extract-to", "output", "b.7z"}, wantErr: true},
		{name: "unknown option", args: []string{"--other"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("parseArgs(%q) = (%+v, %v), want (%+v, error present: %v)", tt.args, got, err, tt.want, tt.wantErr)
			}
		})
	}
}
