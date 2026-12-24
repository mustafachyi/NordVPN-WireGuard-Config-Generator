package client

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

func BenchmarkGetServers(b *testing.B) {
	raw, err := os.ReadFile("../../testdata/server_conformance.json")
	if err != nil {
		b.Fatal(err)
	}
	var fixture struct{ Records []json.RawMessage }
	if err := json.Unmarshal(raw, &fixture); err != nil {
		b.Fatal(err)
	}
	data, err := json.Marshal(fixture.Records)
	if err != nil {
		b.Fatal(err)
	}
	c := newNordClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}, endpoints{servers: "https://example.com"})
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		records, err := c.GetServers(b.Context())
		if err != nil || len(records) == 0 || records[0].Hostname != "us2.example.com" {
			b.Fatalf("got %d records, error %v", len(records), err)
		}
	}
}
