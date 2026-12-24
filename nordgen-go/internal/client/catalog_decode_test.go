package client

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGetServersIsolatesMalformedCatalogueRecords(t *testing.T) {
	fixtureContent, err := os.ReadFile(
		filepath.Join("..", "..", "testdata", "server_conformance.json"),
	)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	var fixture struct {
		Records []jsontext.Value `json:"records"`
	}
	if err := json.Unmarshal(fixtureContent, &fixture); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	catalogue, err := json.Marshal(fixture.Records)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(catalogue)
	}))
	defer server.Close()

	client := newNordClient(server.Client(), endpoints{servers: server.URL})
	streamed, err := client.GetServers(context.Background())
	if err != nil {
		t.Fatalf("GetServers() error = %v", err)
	}
	servers := DecodeServerRecords(fixture.Records)
	if len(servers) != len(fixture.Records) {
		t.Fatalf("DecodeServerRecords() returned %d records, want %d", len(servers), len(fixture.Records))
	}
	valid := []int{0, 1, 2, 3, 7, 8, 9, 10}
	if len(streamed) != len(valid) {
		t.Fatalf("GetServers() returned %d records, want %d", len(streamed), len(valid))
	}
	for i, index := range valid {
		if !reflect.DeepEqual(streamed[i], servers[index]) {
			t.Errorf("GetServers() changed record %d", index)
		}
	}

	for _, index := range []int{4, 5, 6, 11} {
		if servers[index].Hostname != "" || len(servers[index].Locations) != 0 {
			t.Errorf("malformed record %d decoded as %+v", index, servers[index])
		}
	}

	if servers[8].Hostname != "us3.example.com" || len(servers[8].Locations) != 1 {
		t.Fatalf("record with an unused malformed location decoded as %+v", servers[8])
	}
	if servers[9].Hostname != "us4.example.com" || len(servers[9].Groups) != 2 {
		t.Fatalf("record with malformed group entries decoded as %+v", servers[9])
	}
	if servers[10].Hostname != "us5.example.com" || len(servers[10].Technologies) != 1 {
		t.Fatalf("record with malformed technology entries decoded as %+v", servers[10])
	}
}

func TestDecodeServerRecordRejectsMalformedRequiredFields(t *testing.T) {
	validLocation := `{"latitude":1,"longitude":1,"country":{"name":"Country","city":{"name":"City"}}}`
	tests := []string{
		`{}`,
		`{"hostname":"us1.example.com"}`,
		`{"hostname":"us1.example.com","load":10,"locations":{}}`,
		`{"hostname":"us1.example.com","load":10,"locations":[]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[null]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[{"latitude":1}]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[{"latitude":1,"longitude":1,"country":null}]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[{"latitude":1,"longitude":1,"country":{"name":1,"city":{"name":"City"}}}]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[{"latitude":1,"longitude":1,"country":{"name":"Country","city":null}}]}`,
		`{"hostname":"us1.example.com","load":10,"locations":[{"latitude":1,"longitude":1,"country":{"name":"Country","city":{"name":1}}}]}`,
	}

	for _, value := range tests {
		if server := newResponseDecoder(strings.NewReader(value)).server(); len(server.Locations) != 0 {
			t.Errorf("server(%s) = %+v", value, server)
		}
	}

	valid := strings.NewReader(
		`{"hostname":"us1.example.com","load":10,"locations":[` + validLocation + `],"groups":{},"technologies":{}}`,
	)
	server := newResponseDecoder(valid).server()
	if len(server.Locations) == 0 {
		t.Fatal("server() rejected structurally valid required fields")
	}
	if server.Groups != nil || server.Technologies != nil {
		t.Fatalf("optional malformed collections decoded as %+v", server)
	}
}

func TestDecodeOptionalCollectionsIgnoreMalformedEntries(t *testing.T) {
	groups := newResponseDecoder(strings.NewReader(
		`[null,{}, {"identifier":1}, {"identifier":"legacy_standard"}]`,
	)).groups()
	if len(groups) != 1 || groups[0].Identifier != "legacy_standard" {
		t.Fatalf("groups() = %+v", groups)
	}

	technologies := newResponseDecoder(strings.NewReader(
		`[null,{}, {"metadata":{}}, {"metadata":[null,{}, {"name":1,"value":"x"}, {"name":"public_key","value":1}, {"name":"public_key","value":"key"}]}]`,
	)).technologies()
	if len(technologies) != 1 || len(technologies[0].Metadata) != 1 {
		t.Fatalf("technologies() = %+v", technologies)
	}
	metadata := technologies[0].Metadata[0]
	if metadata.Name != "public_key" || metadata.Value != "key" {
		t.Fatalf("metadata = %+v", metadata)
	}
}

func TestCatalogueFieldTypes(t *testing.T) {
	const location = `{"id":0,"latitude":1.5,"longitude":-1e1,"country":{"extra":[],"name":"Country","city":{"extra":null,"name":"City"}}}`
	const server = `{"name":"unused","hostname":"us.example.com","locations":[` + location + `,` + location + `],"groups":[{"identifier":"legacy_standard","metadata":[]}],"technologies":[{"id":1,"metadata":[{"name":"public_key","value":"key","extra":{}}]}],"load":`
	for _, load := range []string{"true", "null", "-1", "101", "1.0", "1e0", "1E1", "999999999999999999999999999999"} {
		if got := newResponseDecoder(strings.NewReader(server + load + "}")).server(); len(got.Locations) != 0 {
			t.Errorf("accepted load %q", load)
		}
	}
	for _, load := range []string{"0", "-0", "100"} {
		got := newResponseDecoder(strings.NewReader(server + load + "}")).server()
		if len(got.Locations) != 1 || got.Locations[0].Longitude != -10 || len(got.Groups) != 1 || len(got.Technologies) != 1 {
			t.Errorf("load %q: got %+v", load, got)
		}
	}
}

func TestMalformedCatalogueDoesNotAccumulateEmptyRecords(t *testing.T) {
	payload := "[" + strings.Repeat("0,", 32768) + "null]"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()
	records, err := newTestClient(server).GetServers(t.Context())
	if err != nil || len(records) != 1 || cap(records) != 1 || len(records[0].Locations) != 0 {
		t.Fatalf("GetServers() returned %d records with capacity %d, error %v", len(records), cap(records), err)
	}
}
