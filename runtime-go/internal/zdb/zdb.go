// Package zdb is a direct, Go-native data layer over ZError's SQLite database.
//
// ZError (the Tauri app) stores its question bank in
// <HOME>/.local/share/zerror/airesponses.db. Phase B exposes this data over
// HTTP so the web frontend no longer needs Tauri's `invoke` bridge.
//
// The schema is owned by ZError; this package only touches the columns it
// needs and never migrates or drops anything.
package zdb

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: no cgo, keeps the binary static
)

// ErrInvalid marks user-input errors that should map to HTTP 400.
var ErrInvalid = errors.New("invalid input")

// DB wraps the ZError question-bank database.
type DB struct {
	sql  *sql.DB
	path string
}

// Store lazily opens the database. ZError creates its SQLite file on first
// launch, which can happen after this service has already started, so the
// connection is opened on demand and re-tried until it succeeds.
type Store struct {
	home string

	mu   sync.Mutex
	db   *DB
	last error
}

// NewStore creates a lazy handle rooted at the ZError HOME directory.
func NewStore(home string) *Store { return &Store{home: home} }

// Get returns the open database, attempting to open it if needed.
func (s *Store) Get() (*DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		if err := s.db.sql.Ping(); err == nil {
			return s.db, nil
		}
		_ = s.db.Close()
		s.db = nil
	}
	db, err := Open(s.home)
	if err != nil {
		s.last = err
		return nil, err
	}
	if !db.schemaReady() {
		_ = db.Close()
		s.last = fmt.Errorf("ZError 数据库尚未初始化完成")
		return nil, s.last
	}
	s.db = db
	s.last = nil
	return db, nil
}

// schemaReady reports whether ZError has created its tables yet.
func (d *DB) schemaReady() bool {
	var n int
	err := d.sql.QueryRow(
		"SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='Folders'").Scan(&n)
	return err == nil && n > 0
}

// Path reports the database location (whether or not it exists yet).
func (s *Store) Path() string {
	return filepath.Join(s.home, ".local", "share", "zerror", "airesponses.db")
}

// Close releases any open connection.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}

// Folder mirrors one row of the Folders table.
type Folder struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ParentID int64  `json:"parentId"`
}

// Question mirrors the columns of AIResponses used by the UI.
type Question struct {
	ID          int64   `json:"id"`
	Question    string  `json:"question"`
	Options     string  `json:"options"`
	Type        string  `json:"type"`
	Answer      string  `json:"answer"`
	FolderID    int64   `json:"folderId"`
	FolderName  string  `json:"folderName"`
	IsAI        bool    `json:"isAi"`
	Importance  int     `json:"importance"`
	Mastery     int     `json:"mastery"`
	Difficulty  int     `json:"difficulty"`
	PendingFix  bool    `json:"pendingCorrection"`
	CreateTime  string  `json:"createTime"`
}

// Page is a paginated question list.
type Page struct {
	Items    []Question `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

// Open locates and opens the database read-write, creating ZError's schema
// when the desktop app has never run (pure-web deployments).
func Open(home string) (*DB, error) {
	path := filepath.Join(home, ".local", "share", "zerror", "airesponses.db")
	_, statErr := os.Stat(path)
	if statErr != nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return nil, fmt.Errorf("无法创建数据目录: %w", err)
		}
	}
	dsn := "file:" + path + "?mode=rwc&_pragma=busy_timeout(5000)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	conn.SetConnMaxIdleTime(2 * time.Minute)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, err
	}
	db := &DB{sql: conn, path: path}
	if !db.schemaReady() {
		if err := db.bootstrap(); err != nil {
			conn.Close()
			return nil, fmt.Errorf("初始化数据库结构失败: %w", err)
		}
	}
	return db, nil
}

// Close releases the connection pool.
func (d *DB) Close() error { return d.sql.Close() }

// Path returns the database file path.
func (d *DB) Path() string { return d.path }

// ---------------- folders ----------------

// ListFolders returns every folder ordered by id.
func (d *DB) ListFolders() ([]Folder, error) {
	rows, err := d.sql.Query("SELECT Id, Name, COALESCE(ParentId,0) FROM Folders ORDER BY Id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Folder, 0, 16)
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// AddFolder inserts a folder and returns its id.
func (d *DB) AddFolder(name string, parentID int64) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("%w: 文件夹名不能为空", ErrInvalid)
	}
	res, err := d.sql.Exec(
		"INSERT INTO Folders (Name, ParentId, CreateTime) VALUES (?, ?, datetime('now'))",
		name, parentID,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// RenameFolder updates a folder's name.
func (d *DB) RenameFolder(id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: 文件夹名不能为空", ErrInvalid)
	}
	_, err := d.sql.Exec("UPDATE Folders SET Name = ? WHERE Id = ?", name, id)
	return err
}

// DeleteFolder removes a folder and re-parents its children to the root.
func (d *DB) DeleteFolder(id int64) error {
	if id == 0 {
		return fmt.Errorf("%w: 不能删除默认文件夹", ErrInvalid)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE Folders SET ParentId = 0 WHERE ParentId = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE AIResponses SET FolderId = 0, FolderName = '默认文件夹' WHERE FolderId = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM Folders WHERE Id = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------- questions ----------------

// ListQuestions returns a page of questions, optionally filtered by folder
// and a case-insensitive substring of the question text.
func (d *DB) ListQuestions(folderID int64, search string, page, pageSize int) (*Page, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	where := make([]string, 0, 2)
	args := make([]any, 0, 4)
	if folderID > 0 {
		where = append(where, "FolderId = ?")
		args = append(args, folderID)
	}
	if s := strings.TrimSpace(search); s != "" {
		where = append(where, "Question LIKE ?")
		args = append(args, "%"+s+"%")
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := d.sql.QueryRow("SELECT COUNT(1) FROM AIResponses"+cond, args...).Scan(&total); err != nil {
		return nil, err
	}

	q := "SELECT Id, Question, COALESCE(Options,''), COALESCE(QuestionType,''), Answer," +
		" COALESCE(FolderId,0), COALESCE(FolderName,'默认文件夹'), COALESCE(IsAi,1)," +
		" COALESCE(Importance,0), COALESCE(Mastery,0), COALESCE(Difficulty,0)," +
		" COALESCE(IsPendingCorrection,0), COALESCE(CreateTime,'')" +
		" FROM AIResponses" + cond + " ORDER BY Id DESC LIMIT ? OFFSET ?"
	rows, err := d.sql.Query(q, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Question, 0, pageSize)
	for rows.Next() {
		var item Question
		if err := rows.Scan(&item.ID, &item.Question, &item.Options, &item.Type, &item.Answer,
			&item.FolderID, &item.FolderName, &item.IsAI, &item.Importance, &item.Mastery,
			&item.Difficulty, &item.PendingFix, &item.CreateTime); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &Page{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

// AddQuestion inserts a question and returns its id.
func (d *DB) AddQuestion(q Question) (int64, error) {
	if strings.TrimSpace(q.Question) == "" {
		return 0, fmt.Errorf("%w: 题目内容不能为空", ErrInvalid)
	}
	if strings.TrimSpace(q.Answer) == "" {
		return 0, fmt.Errorf("%w: 答案不能为空", ErrInvalid)
	}
	folderName := q.FolderName
	if folderName == "" {
		folderName = "默认文件夹"
	}
	res, err := d.sql.Exec(
		`INSERT INTO AIResponses
		 (Question, Options, QuestionType, Answer, CreateTime, FolderId, FolderName, IsAi,
		  Importance, Mastery, Difficulty, IsPendingCorrection)
		 VALUES (?, ?, ?, ?, datetime('now'), ?, ?, ?, ?, ?, ?, ?)`,
		q.Question, q.Options, q.Type, q.Answer, q.FolderID, folderName, boolInt(q.IsAI),
		q.Importance, q.Mastery, q.Difficulty, boolInt(q.PendingFix),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateQuestion patches the editable fields of one question.
func (d *DB) UpdateQuestion(id int64, q Question) error {
	_, err := d.sql.Exec(
		`UPDATE AIResponses SET Question = ?, Options = ?, QuestionType = ?, Answer = ?,
		 FolderId = ?, FolderName = ?, Importance = ?, Mastery = ?, Difficulty = ?
		 WHERE Id = ?`,
		q.Question, q.Options, q.Type, q.Answer,
		q.FolderID, q.FolderName, q.Importance, q.Mastery, q.Difficulty, id,
	)
	return err
}

// DeleteQuestion removes one question.
func (d *DB) DeleteQuestion(id int64) error {
	_, err := d.sql.Exec("DELETE FROM AIResponses WHERE Id = ?", id)
	return err
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
