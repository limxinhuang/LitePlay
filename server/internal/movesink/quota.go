package movesink

import (
	"database/sql"
	"time"
)

// monthKey 按家庭时区（本机时间）自然月归属。
func monthKey(t time.Time) string { return t.Format("2006-01") }

// quotaReserveTx 在接收前预留块长度。额度不足返回 ErrQuota，不写入。
// limit 为 0 表示不限额（账本仍记录用量）。
func (s *Sink) quotaReserveTx(tx *sql.Tx, month string, n int64) error {
	// 回拨到旧月份时拒收，不能利用时钟变化获得额外额度。
	var latest string
	if err := tx.QueryRow("SELECT coalesce(max(month),'') FROM move_quota").Scan(&latest); err != nil {
		return err
	}
	if s.quotaLimit > 0 && month < latest {
		return ErrQuota
	}
	if _, err := tx.Exec(`INSERT INTO move_quota(month,used,reserved) VALUES(?,0,0)
		ON CONFLICT(month) DO NOTHING`, month); err != nil {
		return err
	}
	var used, reserved int64
	if err := tx.QueryRow(`SELECT used,reserved FROM move_quota WHERE month=?`, month).Scan(&used, &reserved); err != nil {
		return err
	}
	if s.quotaLimit > 0 && used+reserved+n > s.quotaLimit {
		return ErrQuota
	}
	_, err := tx.Exec(`UPDATE move_quota SET reserved=reserved+? WHERE month=?`, n, month)
	return err
}

// quotaSettleTx 按实际收到字节入账并核销预留。重发同样计入网络消耗。
func (s *Sink) quotaSettleTx(tx *sql.Tx, month string, reserve, actual int64) error {
	if reserve < 0 || actual < 0 || actual > reserve {
		return ErrQuota
	}
	res, err := tx.Exec("UPDATE move_quota SET reserved=reserved-?, used=used+? WHERE month=? AND reserved>=?", reserve, actual, month, reserve)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrQuota
	}
	return nil
}

// quotaCrashRecover 进程崩溃后未对账的预留暂计已用。
func (s *Sink) quotaCrashRecover() error {
	_, err := s.db.Exec(`UPDATE move_quota SET used=used+reserved, reserved=0 WHERE reserved>0`)
	return err
}
