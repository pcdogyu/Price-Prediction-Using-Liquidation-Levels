package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/notify"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

var (
	makerBotToken    = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	makerChat        = regexp.MustCompile(`^-?[1-9][0-9]{0,18}$`)
	ErrMakerSettings = errors.New("请填写有效的机器人 Token 和数字群组 ID")
)

// Keep the local encryption key separate from the database and bind the
// ciphertext to its owner. Never return the stored token to the browser.
func (s *Service) makerCipher(create bool) (cipher.AEAD, error) {
	if s.cfg.DatabasePath == "" {
		return nil, errors.New("missing database path")
	}
	path := filepath.Join(filepath.Dir(s.cfg.DatabasePath), ".maker-telegram.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return nil, openErr
		}
		_, err = file.Write(key)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid local notification key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Service) MakerTelegram(ctx context.Context, user string) (store.MakerSubscription, error) {
	return s.store.MakerSubscription(ctx, user)
}

func (s *Service) SaveMakerTelegram(ctx context.Context, user, token, chat string) error {
	token, chat = strings.TrimSpace(token), strings.TrimSpace(chat)
	if user == "" || !makerChat.MatchString(chat) || len(token) > 256 || (token != "" && !makerBotToken.MatchString(token)) {
		return ErrMakerSettings
	}
	v, err := s.store.MakerSubscription(ctx, user)
	if err != nil {
		return err
	}
	if token == "" && len(v.Sealed) == 0 {
		return ErrMakerSettings
	}
	box, err := s.makerCipher(token != "")
	if err != nil {
		return err
	}
	if token != "" {
		v.Sealed = box.Seal(nil, nil, []byte(token), []byte(user))
	} else if _, err = box.Open(nil, nil, v.Sealed, []byte(user)); err != nil {
		return err
	}
	v.ChatID, v.EnabledAt = chat, time.Now().UnixMilli()
	return s.store.SaveMakerSubscription(ctx, v)
}

func (s *Service) DeleteMakerTelegram(ctx context.Context, user string) error {
	return s.store.DeleteMakerSubscription(ctx, user)
}

func makerCrossMessage(symbol string, c MakerCross) string {
	direction := "上穿"
	if c.Direction < 0 {
		direction = "下穿"
	}
	effect := "方向未知"
	if c.Effect > 0 {
		effect = "磁吸效应"
	} else if c.Effect < 0 {
		effect = "波动放大"
	}
	if c.Inferred {
		effect += "（推算）"
	}
	at := time.UnixMilli(c.At).In(time.FixedZone("CST", 8*3600))
	return fmt.Sprintf("%s %s Gamma Flip\n北京时间 %s\nFlip 价 %.2f USDT · 1 分钟确认收盘价 %.2f USDT\n穿越后预计%s", symbol, direction, at.Format("2006-01-02 15:04"), c.Flip, c.Price, effect)
}

func (s *Service) makerTelegramLoop(ctx context.Context) {
	sender := notify.NewTelegram(s.cfg.TelegramAPIBase)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.sendMakerCrosses(ctx, now.UTC(), sender); err != nil && ctx.Err() == nil {
				// Transport errors may contain credential-bearing URLs.
				s.log.Warn("maker flip notification cycle failed")
			}
		}
	}
}

func (s *Service) sendMakerCrosses(ctx context.Context, now time.Time, sender notify.Sender) error {
	users, err := s.store.MakerSubscribers(ctx, s.cfg.AuthUsername)
	if err != nil || len(users) == 0 {
		return err
	}
	// Allow the minute collector to finish. Revisit late arrivals for five minutes.
	end := now.Add(-5 * time.Second).Truncate(time.Minute)
	for _, sym := range s.gammaSymbols() {
		h, err := s.makerCrossHistory(ctx, sym, end.Add(-5*time.Minute), end)
		if err != nil {
			return err
		}
		for _, event := range h.Events {
			for _, user := range users {
				v, err := s.store.MakerSubscription(ctx, user)
				if err != nil {
					return err
				}
				if v.EnabledAt == 0 || event.At <= v.EnabledAt {
					continue
				}
				claimed, err := s.store.ClaimMakerCross(ctx, v, sym, event.At)
				if err != nil {
					return err
				}
				if !claimed {
					continue
				}
				status := "failed"
				if box, err := s.makerCipher(false); err == nil {
					if token, err := box.Open(nil, nil, v.Sealed, []byte(user)); err == nil {
						if sender.Send(ctx, string(token), v.ChatID, makerCrossMessage(sym, event)) == nil {
							status = "sent"
						}
					}
				}
				if err := s.store.MakerDelivery(ctx, v, status); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
