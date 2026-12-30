// Package sdkerror carries the SDK-wide sentinel for the still-migrating parts
// of host-sdk. Skeleton facades return it from the methods whose real logic is
// scheduled for a later migration PR; callers must not treat it as a data
// result. Match with errors.Is.
//
// Two sentinels are deliberately distinct and must not be conflated:
//
//   - ErrNotImplemented is a TEMPORARY placeholder: a surface the host has not
//     migrated yet. It is replaced by the real implementation in that
//     surface's own migration PR and must disappear once migration completes.
//     It must NEVER be returned for engine capability absence.
//   - dbcore.ErrNotSupported is the PERMANENT "this engine cannot do this"
//     sentinel, detected at runtime by driving the engine (sqlrisk's
//     ErrUnsupportedRule is the precedent). It survives every migration and
//     must not be removed; host surfaces return it (or re-export it) when an
//     engine lacks a capability.
package sdkerror

import (
	"errors"

	dscore "github.com/Ben-guanzhi/dbcore"
)

// ErrNotImplemented marks an SDK surface whose implementation has not been
// lifted from TableProGo internal yet. Products adopt the surface first and
// replace the stub with a thin adapter (or the kernel-backed implementation)
// in the package's own migration PR. Temporary — never an engine-capability
// answer; that is ErrNotSupported below.
var ErrNotImplemented = errors.New("host-sdk: not implemented")

// ErrNotSupported re-exports dbcore.ErrNotSupported so callers can match the
// permanent "engine cannot do this" sentinel without importing the kernel for
// a single errors.Is check. Returning it preserves the kernel's error code, so
// hosts surface "not available for <engine>" instead of a migration
// placeholder.
var ErrNotSupported = dscore.ErrNotSupported
