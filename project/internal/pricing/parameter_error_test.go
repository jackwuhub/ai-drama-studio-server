package pricing

import (
	"errors"
	"strings"
	"testing"
)

func TestParameterErrorsDescribeCorrectableInput(t *testing.T) {
	c, v := boundedFixture(Second)
	c.AllowedParameters["count"] = ParameterSpec{Minimum: 5, Maximum: 15}
	c.FixedMaximum, c.PlatformMaximum = 15, 15
	c.ReviewMaxPoints = "30"
	for _, tc := range []struct{ raw, field, message string }{
		{`{"size":"small","count":8}`, "", ""},
		{`{"size":"small","count":16}`, "count", "5–15"},
		{`{"size":"small","count":5.5}`, "count", "整数"},
		{`{"size":"wrong","count":8}`, "size", "small"},
		{`{"size":"small"}`, "count", "必填"},
		{`{"size":"small","count":8,"unknown":1}`, "unknown", "不支持"},
	} {
		_, err := DeriveBounds(c, v, []byte(tc.raw))
		if tc.field == "" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		var problem *ParameterError
		if !errors.As(err, &problem) || !errors.Is(err, ErrBounds) || problem.Field != tc.field || !strings.Contains(problem.Message, tc.message) {
			t.Errorf("%s: %#v", tc.raw, err)
		}
	}
}
