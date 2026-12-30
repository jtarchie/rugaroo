//go:build !deep

package rugaroo

// deepLane is `go test -tags deep`, the morning's checks: the examples' vet and golangci-lint, -race, the inlined builds users get, the slow single tests, and no pass cache (decision 621).
const deepLane = false
