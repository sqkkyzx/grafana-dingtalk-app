package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	cardPath     = "/v1.0/card/instances"
	groupType    = "IM_GROUP"
	groupPrefix  = "dtv1.card//" + groupType + "."
	maxKeySize   = 100
	maxValueSize = 1024
)

type cardInput struct {
	OutTrackID string   `json:"outTrackId"`
	CardData   cardData `json:"cardData"`
}

type cardData struct {
	Params map[string]string `json:"cardParamMap"`
}

type createCard struct {
	cardInput
	TemplateID        string            `json:"cardTemplateId"`
	OpenSpaceID       string            `json:"openSpaceId"`
	GroupSpaceModel   groupSpaceModel   `json:"imGroupOpenSpaceModel"`
	GroupDeliverModel groupDeliverModel `json:"imGroupOpenDeliverModel"`
}

type groupSpaceModel struct {
	SupportForward bool `json:"supportForward"`
}

type groupDeliverModel struct {
	RobotCode string `json:"robotCode"`
}

type updateCard struct {
	cardInput
	UpdateOptions cardUpdateOptions `json:"cardUpdateOptions"`
}

type cardUpdateOptions struct {
	UpdateCardDataByKey bool `json:"updateCardDataByKey"`
}

// Send creates and delivers a card to a group or updates the supplied card by ID.
// A caller retrying an operation must reuse the same outTrackID.
func (c *Client) Send(ctx context.Context, create bool, groupID, templateID, outTrackID string, fields map[string]string) error {
	if strings.TrimSpace(outTrackID) == "" {
		return errors.New("DingTalk card tracking ID is required")
	}
	for key, value := range fields {
		if key == "" || len(key) > maxKeySize || !utf8.ValidString(key) {
			return errors.New("DingTalk card field names must contain 1 to 100 bytes of valid UTF-8")
		}
		if len(value) > maxValueSize || !utf8.ValidString(value) {
			return errors.New("DingTalk card field values must contain at most 1024 bytes of valid UTF-8")
		}
	}
	if fields == nil {
		fields = map[string]string{}
	}

	input := cardInput{OutTrackID: outTrackID, CardData: cardData{Params: fields}}
	operation, method, path := "update the card", http.MethodPut, cardPath
	var payload any = updateCard{cardInput: input, UpdateOptions: cardUpdateOptions{UpdateCardDataByKey: true}}
	if create {
		if groupID == "" || strings.ContainsAny(groupID, ";.:") ||
			strings.IndexFunc(groupID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return errors.New("a bare DingTalk openConversationId is required to create a card")
		}
		if strings.TrimSpace(templateID) == "" {
			return errors.New("DingTalk card template ID is required")
		}
		operation, method, path = "create and deliver the card", http.MethodPost, cardPath+"/createAndDeliver"
		payload = createCard{
			cardInput:         input,
			TemplateID:        templateID,
			OpenSpaceID:       groupPrefix + groupID,
			GroupSpaceModel:   groupSpaceModel{SupportForward: false},
			GroupDeliverModel: groupDeliverModel{RobotCode: c.clientID},
		}
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	current, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	response, err := c.call(ctx, operation, method, path, current.value, payload)
	if errors.Is(err, ErrAuthentication) {
		// The first request was rejected by authentication. Retry the same payload once.
		c.invalidateToken(current)
		current, err = c.accessToken(ctx)
		if err != nil {
			return err
		}
		response, err = c.call(ctx, operation, method, path, current.value, payload)
		if errors.Is(err, ErrAuthentication) {
			c.invalidateToken(current)
		}
	}
	if err != nil {
		if create && !errors.Is(err, ErrAuthentication) {
			return fmt.Errorf("%w: %w", ErrDeliveryUnconfirmed, err)
		}
		return err
	}

	if create {
		return confirmDelivery(response, outTrackID, groupID)
	}
	var updated bool
	if response.Success == nil || !*response.Success || json.Unmarshal(response.Result, &updated) != nil || !updated {
		return errors.New("DingTalk did not confirm the card update")
	}
	return nil
}

func confirmDelivery(response apiResponse, outTrackID, groupID string) error {
	var result struct {
		OutTrackID     string `json:"outTrackId"`
		DeliverResults []struct {
			SpaceType string `json:"spaceType"`
			SpaceID   string `json:"spaceId"`
			Success   bool   `json:"success"`
		} `json:"deliverResults"`
	}
	if response.Success == nil || !*response.Success || json.Unmarshal(response.Result, &result) != nil ||
		result.OutTrackID != outTrackID || len(result.DeliverResults) != 1 {
		return ErrDeliveryUnconfirmed
	}
	delivered := result.DeliverResults[0]
	if !delivered.Success || !strings.EqualFold(delivered.SpaceType, groupType) || delivered.SpaceID != groupID {
		return ErrDeliveryUnconfirmed
	}
	return nil
}
