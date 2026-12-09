package controllers

import (
	"testing"
)

func TestParseDestination(t *testing.T) {
	tests := []struct {
		name, in string
		want     destination
		wantErr  bool
	}{
		{name: "valid", in: "team-a/app:latest", want: destination{Namespace: "team-a", Stream: "app", Tag: "latest"}},
		{name: "no namespace", in: "app:latest", wantErr: true},
		{name: "empty namespace", in: "/app:latest", wantErr: true},
		{name: "extra slash", in: "a/b/app:latest", wantErr: true},
		{name: "no tag", in: "team-a/app", wantErr: true},
		{name: "empty stream", in: "team-a/:latest", wantErr: true},
		{name: "empty tag", in: "team-a/app:", wantErr: true},
		{name: "extra colon", in: "team-a/app:v1:x", wantErr: true},
		{name: "empty", in: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseDestination(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
