package monitor

import (
	"os"
	"testing"

	"github.com/abstractivemachines/branchwatch/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
