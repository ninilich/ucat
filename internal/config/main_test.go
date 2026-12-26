package config_test

import (
	"os"
	"testing"

	"github.com/ninilich/ucat/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.RunMain(m, "testdata"))
}
