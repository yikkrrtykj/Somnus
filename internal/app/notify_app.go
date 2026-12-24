package app

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// appSender posts alert cards as the Workspace's Feishu app, for a
// Workspace that has the app but no custom bot webhook.
type appSender struct {
	newAPI func(lark bool, id, secret string) feishubot.API

	mu    sync.Mutex
	api   map[notify.App]feishubot.API
	chats map[notify.App]string
}

// appSenderMax bounds the clients kept; a changed secret or group leaves
// the old one behind.
const appSenderMax = 64

func (s *appSender) post(ctx context.Context, app notify.App, id string, card map[string]any) error {
	s.mu.Lock()
	if s.api == nil || len(s.api) > appSenderMax {
		s.api, s.chats = map[notify.App]feishubot.API{}, map[notify.App]string{}
	}
	api, chat := s.api[app], s.chats[app]
	if api == nil {
		api = s.newAPI(app.Lark, app.ID, app.Secret)
		s.api[app] = api
	}
	s.mu.Unlock()
	if chat == "" {
		var err error
		if chat, err = feishubot.ResolveChat(ctx, api, app.Chat); err != nil {
			return appDeliveryError(err)
		}
		s.mu.Lock()
		s.chats[app] = chat
		s.mu.Unlock()
	}
	err := api.Send(ctx, chat, id, card)
	if err == nil {
		return nil
	}
	var fe *feishubot.Error
	if errors.As(err, &fe) && fe.Code == feishuNotInChat {
		// The group may have been made again under the same name.
		s.mu.Lock()
		delete(s.chats, app)
		s.mu.Unlock()
	}
	return appDeliveryError(err)
}

const (
	feishuNotInChat = 230002
	feishuBadToken  = 99991663
	feishuNoToken   = 99991668
	feishuSending   = 230049 // "the message is being sent"
)

// feishuBusy are Feishu's codes for "slow down": the card was not posted.
var feishuBusy = map[int]bool{99991400: true, 11232: true, 230020: true, 9499: true, feishuSending: true}

// appDeliveryError classifies a failed call as notify.HTTPSender does. Only
// the last call posts the card: whatever fails before it (the token, the
// list of groups) has sent nothing, so it can be tried again.
func appDeliveryError(err error) error {
	if errors.Is(err, feishubot.ErrChatNotFound) || errors.Is(err, feishubot.ErrChatAmbiguous) {
		return &notify.DeliveryError{Code: err.Error()}
	}
	var fe *feishubot.Error
	if !errors.As(err, &fe) {
		return &notify.DeliveryError{Code: "error"}
	}
	posting := fe.Op == "send"
	switch {
	case fe.Cause != nil:
		var de *notify.DeliveryError
		if !errors.As(notify.ClassifyTransport(fe.Cause), &de) {
			return &notify.DeliveryError{Code: "error"}
		}
		if !posting || fe.Unsent {
			return &notify.DeliveryError{Code: de.Code, Retry: true}
		}
		return de
	case fe.HTTP == http.StatusTooManyRequests || fe.HTTP == http.StatusServiceUnavailable:
		return &notify.DeliveryError{Code: "http_" + strconv.Itoa(fe.HTTP), Retry: true}
	case fe.HTTP >= 500:
		return &notify.DeliveryError{Code: "http_" + strconv.Itoa(fe.HTTP), Retry: !posting, Uncertain: posting}
	case fe.Code != 0:
		again := feishuBusy[fe.Code] || fe.Code == feishuBadToken || fe.Code == feishuNoToken
		return &notify.DeliveryError{Code: "feishu_" + strconv.Itoa(fe.Code), Retry: again}
	case fe.HTTP != 0 && fe.HTTP != http.StatusOK:
		return &notify.DeliveryError{Code: "http_" + strconv.Itoa(fe.HTTP)}
	}
	// Answered, but not in a way that says whether it was posted.
	return &notify.DeliveryError{Code: "response_invalid", Retry: !posting, Uncertain: posting}
}
