package accountrecords_test

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	accountrecordsv1 "github.com/mech-machina/machina-sdk-go/corpus/accountrecords/gen/corpus/accountrecords/v1"
)

// TestWireNames pins the proto package and procedure names, so the contract cannot be confused with pkg/record.
func TestWireNames(t *testing.T) {
	if got, want := accountrecordsv1.RecordsServiceName, "corpus.accountrecords.v1.RecordsService"; got != want {
		t.Fatalf("service name = %q, want %q", got, want)
	}
	if got, want := accountrecordsv1.RecordsServicePutProcedure, "/corpus.accountrecords.v1.RecordsService/Put"; got != want {
		t.Fatalf("put procedure = %q, want %q", got, want)
	}
	if got, want := accountrecordsv1.RecordsServiceDeleteAccountProcedure, "/corpus.accountrecords.v1.RecordsService/DeleteAccount"; got != want {
		t.Fatalf("delete procedure = %q, want %q", got, want)
	}
	desc := accountrecordsv1.File_corpus_accountrecords_v1_accountrecords_proto
	if got := string(desc.Package()); got != "corpus.accountrecords.v1" {
		t.Fatalf("proto package = %q", got)
	}
	methods := desc.Services().ByName("RecordsService").Methods()
	var names []string
	for i := range methods.Len() {
		names = append(names, string(methods.Get(i).Name()))
	}
	want := []string{
		"Put", "Get", "List", "DeleteCollection", "DeleteAccount", "ClaimRun", "CheckpointRun",
		"CloseRun", "GetRun", "AcquireLease", "RenewLease", "ReleaseLease", "GetLease",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("methods = %v, want %v", names, want)
	}
}

// TestMessageRoundTrip pins field numbers and types by marshalling a ListResponse and reading it back.
func TestMessageRoundTrip(t *testing.T) {
	in := &accountrecordsv1.ListResponse{
		Records:       []*accountrecordsv1.Record{{Key: "k1", Value: []byte("v1"), ValueHash: []byte{1, 2}, Height: 7}},
		NextPageToken: "next",
	}
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out accountrecordsv1.ListResponse
	if err := proto.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(in, &out) {
		t.Fatalf("round trip differs: %v vs %v", in, &out)
	}
	if out.GetRecords()[0].GetHeight() != 7 || out.GetNextPageToken() != "next" {
		t.Fatalf("fields lost: %v", &out)
	}
}
