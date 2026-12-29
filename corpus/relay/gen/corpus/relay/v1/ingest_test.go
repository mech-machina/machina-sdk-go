package relayv1_test

import (
	"testing"

	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// TestIngestGenerated_ServiceAndHandler pins the generated service descriptor (ten RPCs, route
// names) and that the handler interface has the Unimplemented default.
func TestIngestGenerated_ServiceAndHandler(t *testing.T) {
	var _ relayv1connect.IngestServiceHandler = relayv1connect.UnimplementedIngestServiceHandler{}

	sd := relayv1.File_corpus_relay_v1_ingest_proto.Services().ByName("IngestService")
	if sd == nil {
		t.Fatal("IngestService missing from descriptor")
	}
	if got := sd.Methods().Len(); got != 10 {
		t.Fatalf("methods = %d, want 10", got)
	}
	for _, m := range []string{
		"PutDocument", "PutDocuments", "DeleteDocuments", "GrantReadKey", "RevokeReadKey",
		"GetIngestStatus", "GetChainInfo", "ListDocuments", "CountDocuments",
		"GetDocument",
	} {
		if sd.Methods().ByName(protoreflect.Name(m)) == nil {
			t.Errorf("method %s missing", m)
		}
	}
	if relayv1connect.IngestServicePutDocumentProcedure != "/corpus.relay.v1.IngestService/PutDocument" {
		t.Errorf("route = %q", relayv1connect.IngestServicePutDocumentProcedure)
	}
}

// TestIngestGenerated_TxStateZeroIsUnspecified pins the enum zero value (PB-4) and a field
// number clients depend on.
func TestIngestGenerated_TxStateZeroIsUnspecified(t *testing.T) {
	if relayv1.TxState(0) != relayv1.TxState_TX_STATE_UNSPECIFIED {
		t.Error("zero TxState is not TX_STATE_UNSPECIFIED")
	}
	if relayv1.TxState_TX_STATE_UNKNOWN != 5 {
		t.Errorf("TX_STATE_UNKNOWN = %d, want 5", relayv1.TxState_TX_STATE_UNKNOWN)
	}
}
