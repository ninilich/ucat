//go:build !race

package testenv

// RaceEnabled reports whether the tests are built with the race detector (-race).
const RaceEnabled = false
