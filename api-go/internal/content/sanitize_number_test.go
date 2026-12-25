package content

import (
	"math"
	"testing"
)

// What String(n) gives in JavaScript, checked in Node.
func TestNumberToStringIsJavaScripts(t *testing.T) {
	for n, want := range map[float64]string{
		0: "0", math.Copysign(0, -1): "0", 4: "4", -1.5: "-1.5", 0.000001: "0.000001", 1e-7: "1e-7", -1.25e-9: "-1.25e-9",
		1e20: "100000000000000000000", 1e21: "1e+21", 1.5e300: "1.5e+300", 123456.789: "123456.789",
		math.Inf(1): "Infinity", math.Inf(-1): "-Infinity",
	} {
		if got := numberToString(n); got != want {
			t.Errorf("numberToString(%g) = %q, want %q", n, got, want)
		}
	}
	if got := numberToString(math.NaN()); got != "NaN" {
		t.Errorf("NaN = %q", got)
	}
}
