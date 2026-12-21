package promote

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// A Space accepts up to 128 annotations, with a 1024-byte limit per value.
const (
	recordValueLimit = 1024
	recordEntryLimit = 128
	recordParts      = "parts:v1:"
)

func recordPart(key string, index int) string {
	return key + "-" + strconv.Itoa(index)
}

// A merge patch updates the whole record at once, preserving unrelated
// annotations. Small records keep their original JSON representation.
func deliveryRecordPatch(sp map[string]any, records map[string]any) (map[string]any, error) {
	existing := object(sp, "Annotations")
	patch := make(map[string]any)
	for key, value := range records {
		for name := range existing {
			if strings.HasPrefix(name, key+"-") {
				if i, err := strconv.Atoi(strings.TrimPrefix(name, key+"-")); err == nil && i > 0 {
					patch[name] = nil
				}
			}
		}
		patch[key] = value
		raw, _ := value.(string)
		if len(raw) <= recordValueLimit {
			continue
		}
		// Base64 keeps every slice valid UTF-8 even for non-ASCII paths.
		if base64.StdEncoding.EncodedLen(len(raw)) > recordValueLimit*(recordEntryLimit-1) {
			return nil, fmt.Errorf("the delivery record is too large for a Space")
		}
		data := base64.StdEncoding.EncodeToString([]byte(raw))
		count := (len(data) + recordValueLimit - 1) / recordValueLimit
		patch[key] = recordParts + strconv.Itoa(count)
		for i := 0; i < count; i++ {
			patch[recordPart(key, i+1)] = data[i*recordValueLimit : min((i+1)*recordValueLimit, len(data))]
		}
	}
	count := len(existing)
	for key, value := range patch {
		_, had := existing[key]
		switch {
		case had && value == nil:
			count--
		case !had && value != nil:
			count++
		}
	}
	if count > recordEntryLimit {
		return nil, fmt.Errorf("the delivery record needs more annotations than this Space can hold")
	}
	return patch, nil
}

func readRecord(sp map[string]any, key string, value any) bool {
	annotations := object(sp, "Annotations")
	raw, _ := annotations[key].(string)
	if strings.HasPrefix(raw, recordParts) {
		count, err := strconv.Atoi(strings.TrimPrefix(raw, recordParts))
		if err != nil || count < 1 || count >= recordEntryLimit {
			return false
		}
		var data strings.Builder
		for i := 1; i <= count; i++ {
			part, _ := annotations[recordPart(key, i)].(string)
			if part == "" || len(part) > recordValueLimit || (i < count && len(part) != recordValueLimit) {
				return false
			}
			data.WriteString(part)
		}
		decoded, err := base64.StdEncoding.DecodeString(data.String())
		if err != nil {
			return false
		}
		raw = string(decoded)
	}
	return raw != "" && json.Unmarshal([]byte(raw), value) == nil
}
