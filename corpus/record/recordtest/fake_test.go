package recordtest_test

import (
	"testing"

	"github.com/mech-machina/machina-sdk-go/corpus/record/recordtest"
)

func TestStoreContract(t *testing.T) {
	recordtest.Run(t, recordtest.NewStore())
}
