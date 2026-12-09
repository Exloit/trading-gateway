package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

func formattedTradingViewPayload(payload json.RawMessage) string {
	var formatted bytes.Buffer
	if json.Indent(&formatted, payload, "", "  ") != nil {
		return ""
	}
	return formatted.String()
}

func tradingViewPayload(body string) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &fields) != nil || fields == nil {
		return nil
	}
	removeSecretFields(fields)
	clean, _ := json.Marshal(fields)
	return clean
}

func removeSecretFields(fields map[string]json.RawMessage) {
	for key, value := range fields {
		if strings.EqualFold(key, "secret") {
			delete(fields, key)
			continue
		}
		fields[key] = sanitizePayloadValue(value)
	}
}

func sanitizePayloadValue(value json.RawMessage) json.RawMessage {
	switch value[0] {
	case '{':
		var object map[string]json.RawMessage
		_ = json.Unmarshal(value, &object)
		removeSecretFields(object)
		value, _ = json.Marshal(object)
	case '[':
		var items []json.RawMessage
		_ = json.Unmarshal(value, &items)
		for i := range items {
			items[i] = sanitizePayloadValue(items[i])
		}
		value, _ = json.Marshal(items)
	}
	return value
}

func (o *OrderRecovery) originalSignalPayload(r *http.Request, strategy, signalID string, receivedAt int64, stored json.RawMessage) (json.RawMessage, error) {
	channel, notify := strings.CutPrefix(strategy, "notify:")
	path := "/api/v1/webhook/" + strategy
	var recovered []string
	if notify {
		path = "/api/v1/notify/" + channel
	} else {
		rows, err := o.DB.QueryContext(r.Context(), "SELECT target FROM console_audit WHERE operation='order_recovery' AND result='success'")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var target string
			if err := rows.Scan(&target); err != nil {
				return nil, err
			}
			recovered = append(recovered, target)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var original json.RawMessage
	var matchedRecovery bool
	err := o.readRequests(r, func(row recoveryRequest) {
		decoded, err := url.PathUnescape(row.Path)
		if err != nil || decoded != path || matchedRecovery {
			return
		}
		isRecovery := row.Status >= 400 && slices.Contains(recovered, row.ID)
		if !isRecovery {
			start := row.At.UnixMilli()
			if row.Status != http.StatusAccepted || receivedAt < start || receivedAt-start > row.DurationMS+1 {
				return
			}
		}
		if notify {
			if !matchesNotification(row.Body, stored) {
				return
			}
		} else {
			var fields struct {
				ID string `json:"signal_id"`
			}
			if json.Unmarshal([]byte(row.Body), &fields) != nil || fields.ID != signalID {
				return
			}
		}
		original = tradingViewPayload(row.Body)
		matchedRecovery = isRecovery
	})
	return original, err
}

type notificationPayload struct {
	ID         string    `json:"alert_id"`
	Title      string    `json:"title"`
	Message    string    `json:"message"`
	SourceName string    `json:"source_name"`
	Symbol     string    `json:"symbol"`
	Timestamp  time.Time `json:"timestamp"`
}

func matchesNotification(body string, stored json.RawMessage) bool {
	var original, normalized notificationPayload
	if json.Unmarshal([]byte(body), &original) != nil || json.Unmarshal(stored, &normalized) != nil {
		return false
	}
	original.Title = strings.TrimSpace(original.Title)
	original.Message = strings.TrimSpace(original.Message)
	original.SourceName = strings.TrimSpace(original.SourceName)
	original.Timestamp = original.Timestamp.UTC()
	return original == normalized
}
