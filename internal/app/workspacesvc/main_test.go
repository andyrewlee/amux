package workspacesvc

import (
	"os"
	"testing"

	"github.com/andyrewlee/amux/internal/fsatomic"
)

func TestMain(m *testing.M) {
	fsatomic.SkipSyncInTests()
	os.Exit(m.Run())
}
