// SPDX-License-Identifier: MIT
// © 2026 Hannes Stauss (scalarion@nimblescape.com)
// Licensed under the MIT License. See LICENSE in the repository root for details.

package release

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestWithTries(t *testing.T) {
	waits := []time.Duration{30 * time.Second, 60 * time.Second}
	cases := []struct {
		name   string
		fails  int
		runs   int
		slept  []time.Duration
		failed bool
	}{
		{"the first try passes", 0, 1, nil, false},
		{"the second try passes", 1, 2, waits[:1], false},
		{"the third try passes", 2, 3, waits, false},
		{"every try fails", 5, 3, waits, true},
	}
	for _, c := range cases {
		runs := 0
		var slept []time.Duration
		err := withTries("push", waits, func(d time.Duration) { slept = append(slept, d) }, func() error {
			runs++
			if runs <= c.fails {
				return errors.New("unknown blob " + string(rune('0'+runs)))
			}
			return nil
		})
		if runs != c.runs || !reflect.DeepEqual(slept, c.slept) || (err != nil) != c.failed {
			t.Errorf("%s: %d runs, waits %v, error %v", c.name, runs, slept, err)
		}
		if c.failed && (err == nil || err.Error() != "unknown blob 3") {
			t.Errorf("%s: the error of the last try, got %v", c.name, err)
		}
	}
}
