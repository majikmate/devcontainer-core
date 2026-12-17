// SPDX-License-Identifier: MIT
// © 2026 Hannes Stauss (scalarion@nimblescape.com)
// Licensed under the MIT License. See LICENSE in the repository root for details.

package release

import (
	"time"

	"github.com/majikmate/devcontainer-core/pkg/sys"
)

// pushWaits are the waits before the second and the third push of an image.
// ghcr.io refused the push of devcontainer-dev twice with "unknown blob"
// (2026-12-12 and 2026-12-14), each time on the first push after a new base
// image, when the push mounted the new layers of devcontainer-base. The next
// night the same image passed: its layers were then in the repository.
var pushWaits = []time.Duration{30 * time.Second, 60 * time.Second}

// pushImage pushes a tested image, and pushes it again after a failure, up to
// three times in all. docker push skips the layers that the registry has
// already, so a new try sends only what is missing, and then the manifest.
func pushImage(image string) error {
	return withTries("docker push "+image, pushWaits, time.Sleep, func() error {
		return sys.Run(nil, "docker", "push", image)
	})
}

// withTries runs run, and runs it again after each failure, after the next
// wait of waits (len(waits)+1 tries in all). It returns nil after the first
// success, else the error of the last try.
func withTries(what string, waits []time.Duration, sleep func(time.Duration), run func() error) error {
	for try := 1; ; try++ {
		err := run()
		if err == nil {
			return nil
		}
		if try > len(waits) {
			return err
		}
		wait := waits[try-1]
		sys.Logf("%s failed (try %d of %d): %v", what, try, len(waits)+1, err)
		sys.Logf("The next try starts in %s.", wait)
		sleep(wait)
	}
}
