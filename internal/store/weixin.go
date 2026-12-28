package store

import "time"

const weixinSchema = `CREATE TABLE IF NOT EXISTS weixin_accounts(
 owner TEXT PRIMARY KEY, bot_key TEXT UNIQUE NOT NULL, binding TEXT UNIQUE NOT NULL, payload TEXT NOT NULL,
 worker TEXT NOT NULL DEFAULT '', deadline BIGINT NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS weixin_chats(binding TEXT PRIMARY KEY REFERENCES weixin_accounts(binding) ON DELETE CASCADE, data TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS weixin_claims(message_key TEXT PRIMARY KEY)`

type WeixinAccount struct{ Owner, BotKey, Binding, Payload string }

func (s *Store) WeixinAccounts() ([]WeixinAccount, error) {
	rows, err := s.db.Query("SELECT owner,bot_key,binding,payload FROM weixin_accounts")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []WeixinAccount
	for rows.Next() {
		var a WeixinAccount
		if err := rows.Scan(&a.Owner, &a.BotKey, &a.Binding, &a.Payload); err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}
func (s *Store) BindWeixin(a WeixinAccount) error {
	_, err := s.db.Exec(s.q("INSERT INTO weixin_accounts(owner,bot_key,binding,payload) VALUES(?,?,?,?)"), a.Owner, a.BotKey, a.Binding, a.Payload)
	return err
}
func (s *Store) RemoveWeixin(owner string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(s.q("DELETE FROM weixin_chats WHERE binding IN (SELECT binding FROM weixin_accounts WHERE owner=?)"), owner); err != nil {
		return err
	}
	if _, err = tx.Exec(s.q("DELETE FROM weixin_accounts WHERE owner=?"), owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) WeixinChat(binding string) (string, error) {
	var data string
	err := s.db.QueryRow(s.q("SELECT COALESCE(c.data,'') FROM weixin_accounts a LEFT JOIN weixin_chats c ON a.binding=c.binding WHERE a.binding=?"), binding).Scan(&data)
	return data, err
}
func (s *Store) SaveWeixinChat(binding, old, data string) bool {
	query := "UPDATE weixin_chats SET data=? WHERE binding=? AND data=?"
	if old == "" {
		query = "INSERT INTO weixin_chats(data,binding) SELECT ?,binding FROM weixin_accounts WHERE binding=? AND ?='' ON CONFLICT(binding) DO NOTHING"
	}
	res, err := s.db.Exec(s.q(query), data, binding, old)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}
func (s *Store) LeaseWeixin(binding, worker string) bool {
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(s.q(`UPDATE weixin_accounts SET worker=?,deadline=? WHERE binding=? AND (worker=? OR deadline<=?)`), worker, now+60000, binding, worker, now)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}
func (s *Store) WeixinPayload(binding, worker string) (string, error) {
	var payload string
	err := s.db.QueryRow(s.q("SELECT payload FROM weixin_accounts WHERE binding=? AND worker=?"), binding, worker).Scan(&payload)
	return payload, err
}
func (s *Store) ReleaseWeixin(binding, worker string) {
	_, _ = s.db.Exec(s.q("UPDATE weixin_accounts SET deadline=0 WHERE binding=? AND worker=?"), binding, worker)
}
func (s *Store) SaveWeixin(binding, worker, payload string) bool {
	res, err := s.db.Exec(s.q("UPDATE weixin_accounts SET payload=? WHERE binding=? AND worker=?"), payload, binding, worker)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}
func (s *Store) ClaimWeixin(key string) (bool, error) {
	res, err := s.db.Exec(s.q("INSERT INTO weixin_claims(message_key) VALUES(?) ON CONFLICT(message_key) DO NOTHING"), key)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
