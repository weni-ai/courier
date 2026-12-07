package mercadolivre

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
)

const (
	topicMessages  = "messages"
	topicQuestions = "questions"

	actionCreated = "created"
)

var (
	numericIDRegex        = regexp.MustCompile(`^[0-9]{1,20}$`)
	messageResourceRegex  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	questionResourceRegex = regexp.MustCompile(`^/questions/([0-9]{1,20})$`)
	unsignedIntegerRegex  = regexp.MustCompile(`^[0-9]+$`)
)

var (
	errNotAnObject     = errors.New("body must be a JSON object")
	errInvalidResource = errors.New("field 'resource' must be a non-empty string")
	errInvalidUserID   = errors.New("field 'user_id' must be 1 to 20 digits")
	errInvalidTopic    = errors.New("field 'topic' must be a non-empty string")
	errInvalidAttempts = errors.New("field 'attempts' must be an integer of at least 1")
	errBodyTooLarge    = errors.New("body too large")
)

// notification is the body Mercado Livre posts to the callback. It carries no content, only what to fetch.
type notification struct {
	Resource      string
	UserID        string
	Topic         string
	ApplicationID string
	Attempts      int
	Actions       []string
}

// parseNotification validates the untrusted body. Errors name the field, never its value.
func parseNotification(body []byte) (*notification, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()

	var raw map[string]interface{}
	if err := decoder.Decode(&raw); err != nil || raw == nil {
		return nil, errNotAnObject
	}

	resource, isString := raw["resource"].(string)
	if !isString || resource == "" {
		return nil, errInvalidResource
	}

	userID, isID := decimalString(raw["user_id"])
	if !isID || !numericIDRegex.MatchString(userID) {
		return nil, errInvalidUserID
	}

	topic, isString := raw["topic"].(string)
	if !isString || topic == "" {
		return nil, errInvalidTopic
	}

	attemptsNumber, isNumber := raw["attempts"].(json.Number)
	if !isNumber {
		return nil, errInvalidAttempts
	}
	attempts, err := attemptsNumber.Int64()
	if err != nil || attempts < 1 {
		return nil, errInvalidAttempts
	}

	applicationID, _ := decimalString(raw["application_id"])

	var actions []string
	if rawActions, isList := raw["actions"].([]interface{}); isList {
		for _, rawAction := range rawActions {
			if action, isString := rawAction.(string); isString {
				actions = append(actions, action)
			}
		}
	}

	return &notification{
		Resource:      resource,
		UserID:        userID,
		Topic:         topic,
		ApplicationID: applicationID,
		Attempts:      int(attempts),
		Actions:       actions,
	}, nil
}

// resourceID returns the ML message ID or question ID the notification points at
func (n *notification) resourceID() (string, bool) {
	switch n.Topic {
	case topicMessages:
		if messageResourceRegex.MatchString(n.Resource) {
			return n.Resource, true
		}
	case topicQuestions:
		if match := questionResourceRegex.FindStringSubmatch(n.Resource); match != nil {
			return match[1], true
		}
	}
	return "", false
}

func (n *notification) hasAction(action string) bool {
	for _, a := range n.Actions {
		if a == action {
			return true
		}
	}
	return false
}

// decimalString accepts an ID sent either as a JSON number or as a string, keeping every digit
func decimalString(value interface{}) (string, bool) {
	switch v := value.(type) {
	case json.Number:
		if unsignedIntegerRegex.MatchString(v.String()) {
			return v.String(), true
		}
	case string:
		return v, true
	}
	return "", false
}
