package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode"
)

// parsePortReservations decodes and validates the whole envelope: schema
// version, every reservation ID, interval bounds, and pairwise non-overlap.
// Duplicate JSON keys in the reservations object are ambiguous and rejected;
// a token-level decode is what detects them (encoding/json silently keeps the
// last duplicate when unmarshalling into a map).
func parsePortReservations(raw []byte) (*portReservationFile, error) {
	var head struct {
		Version      *int            `json:"version"`
		Reservations json.RawMessage `json:"reservations"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPortReservationsInvalid, err)
	}
	if head.Version == nil {
		return nil, fmt.Errorf("%w: missing schema version", ErrPortReservationsInvalid)
	}
	if *head.Version > portReservationsFileVersion {
		return nil, fmt.Errorf("port-reservations.json schema version %d (newest known: %d): %w",
			*head.Version, portReservationsFileVersion, ErrUnsupportedSchemaVersion)
	}
	if *head.Version != portReservationsFileVersion {
		return nil, fmt.Errorf("%w: schema version %d", ErrPortReservationsInvalid, *head.Version)
	}

	reservations := map[string]PortReservationInterval{}
	if head.Reservations == nil {
		return &portReservationFile{Version: *head.Version, Reservations: reservations}, nil
	}
	parsed, err := parseReservationEntries(head.Reservations)
	if err != nil {
		return nil, err
	}
	if err := validateNoReservationOverlap(parsed); err != nil {
		return nil, err
	}
	return &portReservationFile{Version: *head.Version, Reservations: parsed}, nil
}

// parseReservationEntries walks the reservations object at token level so a
// duplicated ID — silently collapsed by a map unmarshal — is caught as
// ambiguous input instead of picking one interval arbitrarily.
func parseReservationEntries(raw json.RawMessage) (map[string]PortReservationInterval, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: reservations: %w", ErrPortReservationsInvalid, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("%w: reservations must be an object", ErrPortReservationsInvalid)
	}
	out := make(map[string]PortReservationInterval)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: reservations: %w", ErrPortReservationsInvalid, err)
		}
		id, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: reservations key is not a string", ErrPortReservationsInvalid)
		}
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("%w: duplicate reservation key %q", ErrPortReservationsInvalid, id)
		}
		if !validReservationID(id) {
			return nil, fmt.Errorf("%w: invalid reservation key %q", ErrPortReservationsInvalid, id)
		}
		var iv PortReservationInterval
		if err := dec.Decode(&iv); err != nil {
			return nil, fmt.Errorf("%w: reservation %q: %w", ErrPortReservationsInvalid, id, err)
		}
		if !validReservationInterval(iv) {
			return nil, fmt.Errorf("%w: reservation %q has invalid interval [%d,%d]", ErrPortReservationsInvalid, id, iv.Start, iv.End)
		}
		out[id] = iv
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return nil, fmt.Errorf("%w: reservations: %w", ErrPortReservationsInvalid, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%w: trailing data after reservations", ErrPortReservationsInvalid)
		}
		return nil, fmt.Errorf("%w: reservations: %w", ErrPortReservationsInvalid, err)
	}
	return out, nil
}

// validateNoReservationOverlap rejects envelopes whose intervals collide —
// two IDs claiming the same port is exactly the state the registry exists to
// prevent, so accepting it would launder corruption into allocation.
func validateNoReservationOverlap(reservations map[string]PortReservationInterval) error {
	type entry struct {
		id string
		iv PortReservationInterval
	}
	list := make([]entry, 0, len(reservations))
	for id, iv := range reservations {
		list = append(list, entry{id: id, iv: iv})
	}
	for i := 0; i < len(list); i++ {
		for j := i + 1; j < len(list); j++ {
			a, b := list[i], list[j]
			if a.iv.Start <= b.iv.End && a.iv.End >= b.iv.Start {
				return fmt.Errorf("%w: reservations %q [%d,%d] and %q [%d,%d] overlap",
					ErrPortReservationsInvalid, a.id, a.iv.Start, a.iv.End, b.id, b.iv.Start, b.iv.End)
			}
		}
	}
	return nil
}

// selectReservationBase picks the first configured-size interval at the
// configured base that overlaps no persisted interval and none of the advisory
// avoid intervals. Candidates step on size-aligned boundaries from start so
// allocation is deterministic across instances. -1 means the space is
// exhausted.
func selectReservationBase(reservations map[string]PortReservationInterval, start, size int, avoid []PortReservationInterval) int {
	const maxPort = 65535
	for base := start; base+size-1 <= maxPort; base += size {
		end := base + size - 1
		free := true
		for _, iv := range reservations {
			if base <= iv.End && end >= iv.Start {
				free = false
				break
			}
		}
		if free {
			for _, iv := range avoid {
				if base <= iv.End && end >= iv.Start {
					free = false
					break
				}
			}
		}
		if free {
			return base
		}
	}
	return -1
}

// validReservationRange checks the configured base/width can express at least
// one legal interval, before any allocation arithmetic runs.
func validReservationRange(start, size int) bool {
	const maxPort = 65535
	return size > 0 && start >= 1 && start <= maxPort && size <= maxPort-start+1
}

// validReservationInterval checks one persisted interval: positive width,
// ordered bounds, and wholly inside the TCP port space.
func validReservationInterval(iv PortReservationInterval) bool {
	const maxPort = 65535
	return iv.Start >= 1 && iv.End <= maxPort && iv.Start <= iv.End
}

// validReservationID keeps reservation keys inside the shape a metadata store
// key can have: nonempty, bounded, filename-safe (it is also a metadata
// filename), and free of whitespace and control bytes.
func validReservationID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}
