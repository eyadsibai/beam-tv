package androidtv

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func number(s string) (float64, error) {
	f, ok := textfmt.ParseFloat(s)
	if !ok {
		return 0, fmt.Errorf("could not convert string to float: %s", textfmt.Repr(s))
	}
	if strings.EqualFold(strings.TrimLeft(textfmt.Strip(s), "+-"), "nan") { // (ParseFloat gives -Inf)
		return math.NaN(), nil
	}
	return f, nil
}

// whole is int(float(s)), as a float.
func whole(s string) (float64, error) {
	f, err := number(s)
	switch {
	case err != nil:
		return 0, err
	case math.IsNaN(f):
		return 0, errors.New("cannot convert float NaN to integer")
	case math.IsInf(f, 0):
		return 0, errors.New("cannot convert float infinity to integer")
	}
	return math.Trunc(f), nil
}
