package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// StandFingerprint returns a hash of what of m describes the stand, which stend
// up builds and starts. The keys that a run reads by itself are not in it: vars,
// reset, report and parallel. Nor are the compose files and the env files, only
// their names.
func (m *Manifest) StandFingerprint() (string, error) {
	stand := *m
	stand.Paths = Paths{}
	stand.Vars, stand.Reset, stand.Report, stand.Parallel = nil, Reset{}, "", nil
	data, err := json.Marshal(stand)
	if err != nil {
		return "", fmt.Errorf("hash the manifest: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
