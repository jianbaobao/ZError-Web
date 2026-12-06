package zdb

import (
	"database/sql"
	"fmt"
	"strings"
)

// This file mirrors ZError's Rust command implementations so the HTTP API can
// return byte-compatible JSON (snake_case field names, same shapes).

// Row is the flat projection used by every question query, matching
// map_ai_response_row in the Rust backend.
const questionColumns = `ar.Id, ar.Question, ar.Options, ar.Answer, ar.QuestionType,
	ar.FolderId, f.Name as FolderName, ar.CreateTime, ar.IsAi,
	COALESCE(ar.IsPendingCorrection, 0), COALESCE(ar.Importance, 0),
	COALESCE(ar.Mastery, 0), COALESCE(ar.Difficulty, 0)`

// Row is one question in ZError's JSON shape.
type Row struct {
	ID                  int64   `json:"id"`
	Question            string  `json:"question"`
	Options             *string `json:"options"`
	Answer              *string `json:"answer"`
	QuestionType        *string `json:"question_type"`
	FolderID            int64   `json:"folder_id"`
	FolderName          *string `json:"folder_name"`
	CreateTime          *string `json:"create_time"`
	IsAI                bool    `json:"is_ai"`
	IsPendingCorrection bool    `json:"is_pending_correction"`
	Importance          int     `json:"importance"`
	Mastery             int     `json:"mastery"`
	Difficulty          int     `json:"difficulty"`
}

func scanRows(rows *sql.Rows) ([]Row, error) {
	defer rows.Close()
	out := make([]Row, 0, 32)
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.ID, &r.Question, &r.Options, &r.Answer, &r.QuestionType,
			&r.FolderID, &r.FolderName, &r.CreateTime, &r.IsAI, &r.IsPendingCorrection,
			&r.Importance, &r.Mastery, &r.Difficulty); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetAIResponses returns all questions, optionally filtered by folder (exact).
func (d *DB) GetAIResponses(folderID *int64) ([]Row, error) {
	q := "SELECT " + questionColumns + " FROM AIResponses ar LEFT JOIN Folders f ON ar.FolderId = f.Id"
	args := []any{}
	if folderID != nil {
		q += " WHERE ar.FolderId = ?"
		args = append(args, *folderID)
	}
	q += " ORDER BY ar.CreateTime DESC"
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	return scanRows(rows)
}

// PaginatedResult mirrors PaginatedAIResponses.
type PaginatedResult struct {
	Items []Row `json:"items"`
	Total int   `json:"total"`
}

// PaginatedQuery collects every filter get_paginated_questions accepts.
type PaginatedQuery struct {
	FolderID            *int64
	PendingCorrection   bool
	Page                int
	PageSize            int
	SortOrder           string
	Importance          *int
	Mastery             *int
	Difficulty          *int
}

// GetPaginatedQuestions mirrors get_paginated_questions, including recursive
// folder expansion for folder ids > 0.
func (d *DB) GetPaginatedQuestions(p PaginatedQuery) (*PaginatedResult, error) {
	page := p.Page
	if page < 1 {
		page = 1
	}
	pageSize := p.PageSize
	if pageSize < 1 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}
	offset := (page - 1) * pageSize

	dir := "DESC"
	if strings.EqualFold(p.SortOrder, "asc") {
		dir = "ASC"
	}

	metricAr := metricClause("ar.", p)
	metricPlain := metricClause("", p)

	var total int
	var rows *sql.Rows
	var err error

	switch {
	case p.PendingCorrection:
		if err = d.sql.QueryRow(
			"SELECT COUNT(*) FROM AIResponses WHERE COALESCE(IsPendingCorrection,0)=1"+metricPlain,
		).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = d.sql.Query("SELECT "+questionColumns+
			" FROM AIResponses ar LEFT JOIN Folders f ON ar.FolderId = f.Id"+
			" WHERE COALESCE(ar.IsPendingCorrection,0)=1"+metricAr+
			" ORDER BY ar.CreateTime "+dir+" LIMIT ? OFFSET ?", pageSize, offset)
	case p.FolderID != nil && *p.FolderID == 0:
		if err = d.sql.QueryRow(
			"SELECT COUNT(*) FROM AIResponses WHERE FolderId = 0"+metricPlain,
		).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = d.sql.Query("SELECT "+questionColumns+
			" FROM AIResponses ar INNER JOIN Folders f ON ar.FolderId = f.Id"+
			" WHERE ar.FolderId = 0"+metricAr+
			" ORDER BY ar.CreateTime "+dir+" LIMIT ? OFFSET ?", pageSize, offset)
	case p.FolderID != nil:
		fid := *p.FolderID
		cte := `WITH RECURSIVE folder_tree AS (
			SELECT Id, Name, ParentId FROM Folders WHERE Id = ?
			UNION ALL
			SELECT f.Id, f.Name, f.ParentId FROM Folders f
			INNER JOIN folder_tree ft ON f.ParentId = ft.Id
		) `
		if err = d.sql.QueryRow(cte+
			"SELECT COUNT(*) FROM AIResponses ar INNER JOIN folder_tree ft ON ar.FolderId = ft.Id WHERE 1=1"+metricAr,
			fid).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = d.sql.Query(cte+"SELECT "+questionColumns+
			" FROM AIResponses ar INNER JOIN folder_tree ft ON ar.FolderId = ft.Id"+
			" INNER JOIN Folders f ON ar.FolderId = f.Id WHERE 1=1"+metricAr+
			" ORDER BY ar.CreateTime "+dir+" LIMIT ? OFFSET ?", fid, pageSize, offset)
	default:
		if err = d.sql.QueryRow(
			"SELECT COUNT(*) FROM AIResponses WHERE 1=1"+metricPlain,
		).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = d.sql.Query("SELECT "+questionColumns+
			" FROM AIResponses ar LEFT JOIN Folders f ON ar.FolderId = f.Id"+
			" WHERE 1=1"+metricAr+
			" ORDER BY ar.CreateTime "+dir+" LIMIT ? OFFSET ?", pageSize, offset)
	}
	if err != nil {
		return nil, err
	}
	items, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return &PaginatedResult{Items: items, Total: total}, nil
}

func metricClause(prefix string, p PaginatedQuery) string {
	var b strings.Builder
	add := func(col string, v *int) {
		if v == nil {
			return
		}
		n := *v
		if n < 0 {
			n = 0
		}
		if n > 3 {
			n = 3
		}
		fmt.Fprintf(&b, " AND COALESCE(%s%s,0) = %d", prefix, col, n)
	}
	add("Importance", p.Importance)
	add("Mastery", p.Mastery)
	add("Difficulty", p.Difficulty)
	return b.String()
}

// GetQuestionsRecursive mirrors get_questions_recursive.
func (d *DB) GetQuestionsRecursive(folderID int64) ([]Row, error) {
	res, err := d.GetPaginatedQuestions(PaginatedQuery{FolderID: &folderID, Page: 1, PageSize: 100000})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

// PendingQuestions mirrors get_pending_correction_questions.
func (d *DB) PendingQuestions() ([]Row, error) {
	res, err := d.GetPaginatedQuestions(PaginatedQuery{PendingCorrection: true, Page: 1, PageSize: 100000})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

// PendingCount mirrors get_pending_correction_question_count.
func (d *DB) PendingCount() (int, error) {
	var n int
	err := d.sql.QueryRow("SELECT COUNT(*) FROM AIResponses WHERE COALESCE(IsPendingCorrection,0)=1").Scan(&n)
	return n, err
}

// SetPending mirrors set_question_pending_correction.
func (d *DB) SetPending(id int64, pending bool) error {
	_, err := d.sql.Exec("UPDATE AIResponses SET IsPendingCorrection = ? WHERE Id = ?", boolInt(pending), id)
	return err
}

// FolderQuestionCount mirrors get_folder_question_count (exact, no recursion).
func (d *DB) FolderQuestionCount(folderID int64) (int, error) {
	var n int
	err := d.sql.QueryRow("SELECT COUNT(*) FROM AIResponses WHERE FolderId = ?", folderID).Scan(&n)
	return n, err
}

// FolderPathItem mirrors FolderPathItem.
type FolderPathItem struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// GetFolderPath mirrors get_folder_path (root-first path).
func (d *DB) GetFolderPath(folderID int64) ([]FolderPathItem, error) {
	rows, err := d.sql.Query(`WITH RECURSIVE folder_path AS (
		SELECT Id as id, Name as name, ParentId, 0 as level FROM Folders WHERE Id = ?
		UNION ALL
		SELECT f.Id as id, f.Name as name, f.ParentId, fp.level + 1 as level
		FROM Folders f INNER JOIN folder_path fp ON f.Id = fp.ParentId
		WHERE f.Id != fp.id AND fp.id != 0 AND fp.level < 32
	) SELECT id, name FROM folder_path ORDER BY level DESC`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FolderPathItem, 0, 8)
	for rows.Next() {
		var it FolderPathItem
		if err := rows.Scan(&it.ID, &it.Name); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// FolderStat mirrors FolderStat.
type FolderStat struct {
	FolderID      int64  `json:"folder_id"`
	FolderName    string `json:"folder_name"`
	QuestionCount int    `json:"question_count"`
}

// GetFolderStats mirrors get_folder_stats.
func (d *DB) GetFolderStats() ([]FolderStat, error) {
	rows, err := d.sql.Query(`SELECT f.Id, COALESCE(f.Name, '[未分类]'), COUNT(ar.Id)
		FROM Folders f LEFT JOIN AIResponses ar ON f.Id = ar.FolderId
		GROUP BY f.Id, f.Name ORDER BY COUNT(ar.Id) DESC, f.Name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FolderStat, 0, 16)
	for rows.Next() {
		var s FolderStat
		if err := rows.Scan(&s.FolderID, &s.FolderName, &s.QuestionCount); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MetricBucket mirrors QuestionMetricBucket.
type MetricBucket struct {
	Importance int `json:"importance"`
	Mastery    int `json:"mastery"`
	Difficulty int `json:"difficulty"`
	Count      int `json:"count"`
}

// GetMetricStats mirrors get_question_metric_stats.
func (d *DB) GetMetricStats(folderID *int64, pendingOnly bool) ([]MetricBucket, error) {
	base := "SELECT COALESCE(Importance,0), COALESCE(Mastery,0), COALESCE(Difficulty,0), COUNT(*) FROM AIResponses"
	var q string
	var args []any
	switch {
	case pendingOnly:
		q = base + " WHERE COALESCE(IsPendingCorrection,0)=1 GROUP BY 1,2,3"
	case folderID != nil && *folderID == 0:
		q = base + " WHERE FolderId = 0 GROUP BY 1,2,3"
	case folderID != nil:
		q = `WITH RECURSIVE folder_tree AS (
			SELECT Id FROM Folders WHERE Id = ?
			UNION ALL SELECT f.Id FROM Folders f INNER JOIN folder_tree ft ON f.ParentId = ft.Id
		) SELECT COALESCE(ar.Importance,0), COALESCE(ar.Mastery,0), COALESCE(ar.Difficulty,0), COUNT(*)
		FROM AIResponses ar INNER JOIN folder_tree ft ON ar.FolderId = ft.Id GROUP BY 1,2,3`
		args = append(args, *folderID)
	default:
		q = base + " GROUP BY 1,2,3"
	}
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MetricBucket, 0, 8)
	for rows.Next() {
		var b MetricBucket
		if err := rows.Scan(&b.Importance, &b.Mastery, &b.Difficulty, &b.Count); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetQuestionsByIDs mirrors get_questions_by_ids.
func (d *DB) GetQuestionsByIDs(ids []int64) ([]Row, error) {
	if len(ids) == 0 {
		return []Row{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := d.sql.Query("SELECT "+questionColumns+
		" FROM AIResponses ar LEFT JOIN Folders f ON ar.FolderId = f.Id"+
		" WHERE ar.Id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	return scanRows(rows)
}

// DeleteQuestions mirrors delete_questions (also clears graph/practice rows).
func (d *DB) DeleteQuestions(ids []int64) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.Exec("DELETE FROM QuestionKnowledgeNodes WHERE QuestionId = ?", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM QuestionPracticeHistory WHERE QuestionId = ?", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM AIResponses WHERE Id = ?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// collectSubtree returns a folder and its descendants (id 0 is only itself).
func (d *DB) collectSubtree(id int64) ([]int64, error) {
	if id == 0 {
		return []int64{0}, nil
	}
	rows, err := d.sql.Query(`WITH RECURSIVE folder_tree AS (
		SELECT Id FROM Folders WHERE Id = ?
		UNION ALL
		SELECT f.Id FROM Folders f INNER JOIN folder_tree ft ON f.ParentId = ft.Id
		WHERE f.Id != ft.Id AND f.Id != 0
	) SELECT Id FROM folder_tree`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		ids = append(ids, v)
	}
	if len(ids) == 0 {
		ids = []int64{id}
	}
	return ids, rows.Err()
}

// ClearFolderQuestions mirrors clear_folder_questions.
func (d *DB) ClearFolderQuestions(id int64) error {
	ids, err := d.collectSubtree(id)
	if err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, fid := range ids {
		if _, err := tx.Exec("DELETE FROM QuestionKnowledgeNodes WHERE QuestionId IN (SELECT Id FROM AIResponses WHERE FolderId = ?)", fid); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM AIResponses WHERE FolderId = ?", fid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteFolder mirrors delete_folder.
func (d *DB) DeleteFolderEx(id int64, deleteQuestions bool) error {
	if id == 0 {
		return fmt.Errorf("%w: 默认文件夹不能被删除", ErrInvalid)
	}
	ids, err := d.collectSubtree(id)
	if err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if deleteQuestions {
		for _, fid := range ids {
			if _, err := tx.Exec("DELETE FROM QuestionKnowledgeNodes WHERE QuestionId IN (SELECT Id FROM AIResponses WHERE FolderId = ?)", fid); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM AIResponses WHERE FolderId = ?", fid); err != nil {
				return err
			}
		}
	} else {
		var parentID int64
		_ = tx.QueryRow("SELECT ParentId FROM Folders WHERE Id = ?", id).Scan(&parentID)
		for _, fid := range ids {
			if _, err := tx.Exec("UPDATE AIResponses SET FolderId = ? WHERE FolderId = ?", parentID, fid); err != nil {
				return err
			}
		}
	}
	for _, fid := range ids {
		if _, err := tx.Exec("DELETE FROM Folders WHERE Id = ?", fid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MoveFolder mirrors move_folder (cycle-safe).
func (d *DB) MoveFolder(id, parentID int64) error {
	if id == 0 {
		return fmt.Errorf("%w: 默认文件夹不能移动", ErrInvalid)
	}
	if id == parentID {
		return fmt.Errorf("%w: 不能移动到自身", ErrInvalid)
	}
	if parentID != 0 {
		var cycle bool
		err := d.sql.QueryRow(`WITH RECURSIVE ancestors AS (
			SELECT Id, ParentId, 0 as level FROM Folders WHERE Id = ?
			UNION ALL
			SELECT f.Id, f.ParentId, a.level + 1 FROM Folders f
			INNER JOIN ancestors a ON f.Id = a.ParentId
			WHERE f.Id != a.Id AND a.Id != 0 AND a.level < 32
		) SELECT EXISTS(SELECT 1 FROM ancestors WHERE Id = ?)`, parentID, id).Scan(&cycle)
		if err != nil {
			return err
		}
		if cycle {
			return fmt.Errorf("%w: 不能移动到自己的子文件夹", ErrInvalid)
		}
	}
	_, err := d.sql.Exec("UPDATE Folders SET ParentId = ? WHERE Id = ?", parentID, id)
	return err
}

// MoveQuestion mirrors move_question.
func (d *DB) MoveQuestion(questionID, targetFolderID int64) error {
	_, err := d.sql.Exec("UPDATE AIResponses SET FolderId = ? WHERE Id = ?", targetFolderID, questionID)
	return err
}

// CopyQuestion mirrors copy_question.
func (d *DB) CopyQuestion(questionID, targetFolderID int64) error {
	var q, a string
	var o, qt *string
	var isAI bool
	var pending bool
	var importance, mastery, difficulty int
	err := d.sql.QueryRow(`SELECT Question, Options, Answer, QuestionType, IsAi,
		COALESCE(IsPendingCorrection,0), COALESCE(Importance,0), COALESCE(Mastery,0), COALESCE(Difficulty,0)
		FROM AIResponses WHERE Id = ?`, questionID).
		Scan(&q, &o, &a, &qt, &isAI, &pending, &importance, &mastery, &difficulty)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`INSERT INTO AIResponses
		(Question, Options, Answer, QuestionType, FolderId, IsAi, IsPendingCorrection, Importance, Mastery, Difficulty, CreateTime)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
		q, o, a, qt, targetFolderID, boolInt(isAI), boolInt(pending), importance, mastery, difficulty)
	return err
}

// AddFolder is defined in zdb.go; RenameFolder likewise.

// AddQuestionFull mirrors add_question with the metric fields and returns the row.
func (d *DB) AddQuestionFull(content string, options, answer, questionType *string, folderID int64,
	isAI bool, importance, mastery, difficulty int) (*Row, error) {
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("%w: 题目内容不能为空", ErrInvalid)
	}
	ans := ""
	if answer != nil {
		ans = *answer
	}
	if isAI && strings.TrimSpace(ans) == "" {
		return nil, fmt.Errorf("%w: AI 处理结果答案为空，不保存题目", ErrInvalid)
	}
	importance = clamp03(importance)
	mastery = clamp03(mastery)
	difficulty = clamp03(difficulty)

	target, err := d.targetFolderID(folderID)
	if err != nil {
		return nil, err
	}
	res, err := d.sql.Exec(`INSERT INTO AIResponses
		(Question, Options, Answer, QuestionType, FolderId, IsAi, Importance, Mastery, Difficulty, CreateTime)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
		content, options, ans, questionType, target, boolInt(isAI), importance, mastery, difficulty)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return d.questionByID(id)
}

// targetFolderID mirrors get_target_folder_id: if the folder has children, use
// (or create) its "[未分类]" child.
func (d *DB) targetFolderID(parentID int64) (int64, error) {
	if parentID == 0 {
		return 0, nil
	}
	var hasChildren bool
	if err := d.sql.QueryRow("SELECT EXISTS(SELECT 1 FROM Folders WHERE ParentId = ?)", parentID).Scan(&hasChildren); err != nil {
		return 0, err
	}
	if !hasChildren {
		return parentID, nil
	}
	var uncatID int64
	err := d.sql.QueryRow("SELECT Id FROM Folders WHERE ParentId = ? AND Name = '[未分类]'", parentID).Scan(&uncatID)
	if err == nil {
		return uncatID, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	res, err := d.sql.Exec("INSERT INTO Folders (Name, ParentId, CreateTime) VALUES ('[未分类]', ?, datetime('now'))", parentID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) questionByID(id int64) (*Row, error) {
	rows, err := d.sql.Query("SELECT "+questionColumns+
		" FROM AIResponses ar LEFT JOIN Folders f ON ar.FolderId = f.Id WHERE ar.Id = ?", id)
	if err != nil {
		return nil, err
	}
	list, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("题目不存在")
	}
	return &list[0], nil
}

// UpdateQuestionPatch mirrors update_question: only provided fields change and
// content edits clear the pending-correction flag.
func (d *DB) UpdateQuestionPatch(id int64, fields map[string]any) error {
	sets := make([]string, 0, 8)
	args := make([]any, 0, 9)
	contentChanged := false

	strField := func(col, key string) {
		if v, ok := fields[key]; ok && v != nil {
			s := v.(string)
			sets = append(sets, col+" = ?")
			args = append(args, s)
			if col == "Question" || col == "Options" || col == "Answer" || col == "QuestionType" {
				contentChanged = true
			}
		}
	}
	strField("Question", "question")
	strField("Options", "options")
	strField("Answer", "answer")
	strField("QuestionType", "question_type")

	intField := func(col, key string) {
		if v, ok := fields[key]; ok && v != nil {
			sets = append(sets, col+" = ?")
			args = append(args, clamp03(int(v.(float64))))
		}
	}
	intField("Importance", "importance")
	intField("Mastery", "mastery")
	intField("Difficulty", "difficulty")

	if len(sets) == 0 {
		return nil
	}
	if contentChanged {
		sets = append(sets, "IsPendingCorrection = 0")
	}
	args = append(args, id)
	_, err := d.sql.Exec("UPDATE AIResponses SET "+strings.Join(sets, ", ")+" WHERE Id = ?", args...)
	return err
}

func clamp03(v int) int {
	if v < 0 {
		return 0
	}
	if v > 3 {
		return 3
	}
	return v
}

// FolderJSON mirrors ZError's Folder serialization (snake_case).
type FolderJSON struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	ParentID   int64   `json:"parent_id"`
	CreateTime *string `json:"create_time"`
}

// GetFoldersJSON mirrors get_folders (ordered by name).
func (d *DB) GetFoldersJSON() ([]FolderJSON, error) {
	rows, err := d.sql.Query("SELECT Id, Name, COALESCE(ParentId,0), CreateTime FROM Folders ORDER BY Name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FolderJSON, 0, 16)
	for rows.Next() {
		var f FolderJSON
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.CreateTime); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SearchQuestions is the exported wrapper for search_questions_fuzzy/page.
func (d *DB) SearchQuestions(keyword string, folderID *int64, pendingOnly bool, page, pageSize int, asc bool) (*PaginatedResult, error) {
	return d.searchQuestions(keyword, folderID, pendingOnly, page, pageSize, asc)
}

// searchQuestions mirrors search_questions with a normalized LIKE match over
// ZError's QuestionSearchText (which already folds punctuation and spacing).
func (d *DB) searchQuestions(keyword string, folderID *int64, pendingOnly bool, page, pageSize int, asc bool) (*PaginatedResult, error) {
	norm := compactSpacing(normalizeSearchText(keyword))
	if norm == "" {
		return &PaginatedResult{Items: []Row{}, Total: 0}, nil
	}
	dir := "DESC"
	if asc {
		dir = "ASC"
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 100000
	}
	offset := (page - 1) * pageSize

	where := []string{"(st.Title LIKE ? OR st.Options LIKE ? OR st.Answer LIKE ?)"}
	like := "%" + norm + "%"
	args := []any{like, like, like}
	if pendingOnly {
		where = append(where, "COALESCE(ar.IsPendingCorrection,0)=1")
	}
	var cte string
	if folderID != nil && *folderID != 0 {
		cte = `WITH RECURSIVE folder_tree AS (
			SELECT Id FROM Folders WHERE Id = ?
			UNION ALL SELECT f.Id FROM Folders f INNER JOIN folder_tree ft ON f.ParentId = ft.Id
		) `
		where = append(where, "ar.FolderId IN (SELECT Id FROM folder_tree)")
	}
	cond := " WHERE " + strings.Join(where, " AND ")

	countQuery := cte + "SELECT COUNT(*) FROM QuestionSearchText st INNER JOIN AIResponses ar ON ar.Id = st.Id" + cond
	argsCount := append([]any{}, args...)
	if folderID != nil && *folderID != 0 {
		argsCount = append([]any{*folderID}, argsCount...)
	}
	var total int
	if err := d.sql.QueryRow(countQuery, argsCount...).Scan(&total); err != nil {
		return nil, err
	}

	dataQuery := cte + "SELECT " + questionColumns +
		" FROM QuestionSearchText st INNER JOIN AIResponses ar ON ar.Id = st.Id" +
		" LEFT JOIN Folders f ON ar.FolderId = f.Id" + cond +
		" ORDER BY ar.CreateTime " + dir + " LIMIT ? OFFSET ?"
	argsData := append([]any{}, argsCount...)
	argsData = append(argsData, pageSize, offset)
	rows, err := d.sql.Query(dataQuery, argsData...)
	if err != nil {
		return nil, err
	}
	items, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return &PaginatedResult{Items: items, Total: total}, nil
}
