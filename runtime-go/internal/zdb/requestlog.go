package zdb

import (
	"encoding/json"
	"time"
)

// RequestLog mirrors the row shape ZError's get_request_logs returns.
// The frontend maps these snake_case fields, so the names must match.
type RequestLog struct {
	ID           string            `json:"id"`
	Timestamp    string            `json:"timestamp"`
	Method       string            `json:"method"`
	Path         string            `json:"path"`
	Status       *int              `json:"status"`
	ResponseTime *int64            `json:"response_time"`
	RequestBody  *string           `json:"request_body"`
	ResponseBody *string           `json:"response_body"`
	Headers      map[string]string `json:"headers"`
	IP           *string           `json:"ip"`
	UserAgent    *string           `json:"user_agent"`
	Stage        string            `json:"stage"`
}

// LogEntry is the input for InsertRequestLog.
type LogEntry struct {
	ID           string            `json:"id"`
	Method       string            `json:"method"`
	Path         string            `json:"path"`
	Status       int               `json:"status"`
	ResponseTime int64             `json:"response_time"`
	RequestBody  string            `json:"request_body"`
	ResponseBody string            `json:"response_body"`
	Headers      map[string]string `json:"headers"`
	IP           string            `json:"ip"`
	UserAgent    string            `json:"user_agent"`
	Stage        string            `json:"stage"`
}

// MaxRequestLogs bounds the table like ZError's logger does.
const MaxRequestLogs = 1000

// InsertRequestLog appends a log row and trims the table.
func (d *DB) InsertRequestLog(e LogEntry) error {
	headers := ""
	if len(e.Headers) > 0 {
		if raw, err := json.Marshal(e.Headers); err == nil {
			headers = string(raw)
		}
	}
	stage := e.Stage
	if stage == "" {
		stage = "completed"
	}
	_, err := d.sql.Exec(`INSERT INTO RequestLogs
		(RequestId, Timestamp, Method, Path, Status, ResponseTime, RequestBody, ResponseBody, Headers, Ip, UserAgent, Stage)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, time.Now().UTC().Format(time.RFC3339), e.Method, e.Path,
		e.Status, e.ResponseTime, e.RequestBody, e.ResponseBody,
		nullIfEmpty(headers), nullIfEmpty(e.IP), nullIfEmpty(e.UserAgent), stage,
	)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(
		"DELETE FROM RequestLogs WHERE LogId NOT IN (SELECT LogId FROM RequestLogs ORDER BY LogId DESC LIMIT ?)",
		MaxRequestLogs)
	return err
}

// LoadRequestLogs returns the newest logs first.
func (d *DB) LoadRequestLogs(limit int) ([]RequestLog, error) {
	if limit <= 0 {
		limit = MaxRequestLogs
	}
	rows, err := d.sql.Query(`SELECT RequestId, Timestamp, Method, Path, Status, ResponseTime,
		RequestBody, ResponseBody, Headers, Ip, UserAgent, Stage
		FROM RequestLogs ORDER BY LogId DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RequestLog, 0, 32)
	for rows.Next() {
		var (
			entry    RequestLog
			status   *int
			respTime *int64
			body     *string
			respBody *string
			headers  *string
			ip       *string
			ua       *string
		)
		if err := rows.Scan(&entry.ID, &entry.Timestamp, &entry.Method, &entry.Path,
			&status, &respTime, &body, &respBody, &headers, &ip, &ua, &entry.Stage); err != nil {
			return nil, err
		}
		entry.Status = status
		entry.ResponseTime = respTime
		entry.RequestBody = body
		entry.ResponseBody = respBody
		entry.IP = ip
		entry.UserAgent = ua
		if headers != nil && *headers != "" {
			_ = json.Unmarshal([]byte(*headers), &entry.Headers)
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// ClearRequestLogs empties the log table.
func (d *DB) ClearRequestLogs() error {
	_, err := d.sql.Exec("DELETE FROM RequestLogs")
	return err
}

// IncrementDailyRequestCount bumps today's counter.
func (d *DB) IncrementDailyRequestCount() error {
	today := time.Now().Format("2006-01-02")
	_, err := d.sql.Exec(`INSERT INTO DailyRequestCounts (Day, Count) VALUES (?, 1)
		ON CONFLICT(Day) DO UPDATE SET Count = Count + 1`, today)
	return err
}

// DailyRequestCount is one day's counter.
type DailyRequestCount struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

// DailyRequestCounts returns the last year of counters.
func (d *DB) DailyRequestCounts() ([]DailyRequestCount, error) {
	rows, err := d.sql.Query(`SELECT Day, Count FROM DailyRequestCounts
		WHERE Day >= DATE('now', '-364 days') ORDER BY Day ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DailyRequestCount, 0, 32)
	for rows.Next() {
		var item DailyRequestCount
		if err := rows.Scan(&item.Day, &item.Count); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}