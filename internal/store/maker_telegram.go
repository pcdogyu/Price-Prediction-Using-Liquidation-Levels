package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type MakerSubscription struct {
	User      string `json:"-"`
	Sealed    []byte `json:"-"`
	ChatID    string `json:"chat_id"`
	EnabledAt int64  `json:"enabled_at"`
	AttemptAt int64  `json:"attempt_at"`
	Delivery  string `json:"delivery"`
}

func (s *Store) MakerSubscription(ctx context.Context, user string) (MakerSubscription, error) {
	v := MakerSubscription{User: user}
	err := s.auth().QueryRowContext(ctx, `SELECT sealed_token,chat_id,enabled_ts,attempt_ts,delivery FROM maker_telegram WHERE username=?`, user).
		Scan(&v.Sealed, &v.ChatID, &v.EnabledAt, &v.AttemptAt, &v.Delivery)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	return v, err
}

func (s *Store) SaveMakerSubscription(ctx context.Context, v MakerSubscription) error {
	_, err := s.auth().ExecContext(ctx, `INSERT INTO maker_telegram(username,sealed_token,chat_id,enabled_ts,btc_ts,eth_ts)
 VALUES(?,?,?,?,?,?) ON CONFLICT(username) DO UPDATE SET sealed_token=excluded.sealed_token,chat_id=excluded.chat_id,
 enabled_ts=excluded.enabled_ts,btc_ts=excluded.btc_ts,eth_ts=excluded.eth_ts,attempt_ts=0,delivery=''`,
		v.User, v.Sealed, v.ChatID, v.EnabledAt, v.EnabledAt, v.EnabledAt)
	return err
}

func (s *Store) DeleteMakerSubscription(ctx context.Context, user string) error {
	_, err := s.auth().ExecContext(ctx, `DELETE FROM maker_telegram WHERE username=?`, user)
	return err
}

func (s *Store) MakerSubscribers(ctx context.Context, primary string) ([]string, error) {
	rows, err := s.auth().QueryContext(ctx, `SELECT m.username FROM maker_telegram m LEFT JOIN auth_users a USING(username)
 WHERE m.enabled_ts>0 AND (a.disabled=0 OR (a.username IS NULL AND m.username=?))`, primary)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var user string
		if err := rows.Scan(&user); err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

// Reserve each confirmed close before contacting Telegram. A restart, a repeat
// poll or a changed subscription cannot replay it to another group.
func (s *Store) ClaimMakerCross(ctx context.Context, v MakerSubscription, symbol string, at int64) (bool, error) {
	column := "btc_ts"
	if symbol == "ETHUSDT" {
		column = "eth_ts"
	} else if symbol != "BTCUSDT" {
		return false, errors.New("unknown maker symbol")
	}
	res, err := s.auth().ExecContext(ctx, `UPDATE maker_telegram SET `+column+`=?,attempt_ts=?,delivery='sending'
 WHERE username=? AND enabled_ts=? AND `+column+`<? AND NOT EXISTS (SELECT 1 FROM auth_users WHERE username=? AND disabled=1)`,
		at, time.Now().UnixMilli(), v.User, v.EnabledAt, at, v.User)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) MakerDelivery(ctx context.Context, v MakerSubscription, status string) error {
	_, err := s.auth().ExecContext(ctx, `UPDATE maker_telegram SET delivery=? WHERE username=? AND enabled_ts=?`, status, v.User, v.EnabledAt)
	return err
}
