package tree

import (
	"encoding/json"
	"fmt"
)

// UnmarshalJSON reads an op under its snake_case keys (old_blob_id,
// old_position, blob_id) or the camelCase spellings callers still send
// (oldBlobId, oldPosition, blobId); the snake_case key wins when both are
// present.
func (w *WireOp) UnmarshalJSON(raw []byte) error {
	var keys map[string]json.RawMessage
	err := json.Unmarshal(raw, &keys)
	if err != nil {
		return fmt.Errorf("decoding a wire op: %w", err)
	}
	type plain WireOp
	err = json.Unmarshal(raw, (*plain)(w))
	if err != nil {
		return fmt.Errorf("decoding a wire op: %w", err)
	}
	for _, legacy := range []struct {
		camel, snake string
		into         *string
	}{
		{"oldBlobId", "old_blob_id", &w.OldBlobID},
		{"oldPosition", "old_position", &w.OldPosition},
		{"blobId", "blob_id", &w.BlobID},
	} {
		value, has := keys[legacy.camel]
		if _, snake := keys[legacy.snake]; !has || snake {
			continue
		}
		err = json.Unmarshal(value, legacy.into)
		if err != nil {
			return fmt.Errorf("decoding a wire op's %s: %w", legacy.camel, err)
		}
	}

	return nil
}
