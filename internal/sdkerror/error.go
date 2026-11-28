// Package sdkerror carries the SDK-wide sentinel for the still-migrating parts
// of host-sdk. Skeleton facades return it from the methods whose real logic is
// scheduled for a later migration PR; callers must not treat it as a data
// result. Match with errors.Is.
package sdkerror

import "errors"

// ErrNotImplemented marks an SDK surface whose implementation has not been
// lifted from TableProGo internal yet. Products adopt the surface first and
// replace the stub with a thin adapter (or the kernel-backed implementation)
// in the package's own migration PR.
var ErrNotImplemented = errors.New("host-sdk: not implemented")
