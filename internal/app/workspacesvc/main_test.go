package workspacesvc

import (
	"os"
	"testing"

	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/fsatomic"
)

func TestMain(m *testing.M) {
	// Script trust fixtures use a temporary HOME.
	_ = os.Unsetenv(config.DataDirEnvVar)
	fsatomic.SkipSyncInTests()
	os.Exit(m.Run())
}
