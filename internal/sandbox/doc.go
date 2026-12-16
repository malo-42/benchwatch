// Package sandbox runs untrusted code in a disposable container.
//
// Every container has no network (unless the Spec asks for one), a
// read-only root filesystem, no Linux capabilities, bounded memory without
// swap, bounded processes and optionally fixed CPUs. Its commands run as
// the user of the process, or as the user of the Spec. The host directories
// it needs are mounted at the same path, so paths stay valid inside and
// outside. A container is removed by force when its command ends, even on
// errors or cancellation, and Prune removes the ones a killed process left
// behind, found by their Label.
package sandbox
