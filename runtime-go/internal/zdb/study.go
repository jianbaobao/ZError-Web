package zdb

import (
	"database/sql"
	"math"
	"strings"
	"time"
)

// This file ports ZError's spaced-repetition model (database/forgetting.rs) so
// the web build reports the same progress numbers as the desktop app.

func clampMastery(v int) int {
	if v < 0 {
		return 0
	}
	if v > 3 {
		return 3
	}
	return v
}

func clampStage(v int) int {
	if v < 0 {
		return 0
	}
	if v > 6 {
		return 6
	}
	return v
}

func forgettingStrengthDays(stage int) float64 {
	switch clampStage(stage) {
	case 0:
		return 0.5
	case 1:
		return 1.0
	case 2:
		return 2.0
	case 3:
		return 4.0
	case 4:
		return 7.0
	case 5:
		return 15.0
	default:
		return 30.0
	}
}

// lapseForgetting decays retention as days pass without review.
func lapseForgetting(stage int, days float64) (int, float64, float64) {
	stage = clampStage(stage)
	retention := 1.0
	for stage > 0 && days > forgettingStrengthDays(stage) {
		retention *= math.Exp(-1)
		days -= forgettingStrengthDays(stage)
		stage--
	}
	retention *= math.Exp(-days / forgettingStrengthDays(stage))
	return stage, days, retention
}

// parseReviewedAt accepts RFC3339 or "2006-01-02 15:04:05" (UTC).
func parseReviewedAt(raw string) (time.Time, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse("2006-01-02 15:04:05", text); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func daysSinceReviewed(raw string) float64 {
	at, ok := parseReviewedAt(raw)
	if !ok {
		return 0
	}
	secs := time.Since(at).Seconds()
	if secs < 0 {
		secs = 0
	}
	return secs / 86400
}

// nodeRetention returns nil when the node has never been studied.
func nodeRetention(mastery, stage int, lastReviewed string) *float64 {
	reviewed := strings.TrimSpace(lastReviewed)
	if mastery == 0 && clampStage(stage) == 0 && reviewed == "" {
		return nil
	}
	_, _, retention := lapseForgetting(stage, daysSinceReviewed(reviewed))
	return &retention
}

func averageRetention(scores []*float64) *float64 {
	if len(scores) == 0 {
		return nil
	}
	allNil := true
	total := 0.0
	for _, score := range scores {
		if score != nil {
			allNil = false
			total += *score
		}
	}
	if allNil {
		return nil
	}
	avg := total / float64(len(scores))
	return &avg
}

type memoryItem struct {
	id           int64
	mastery      int
	stage        int
	parentID     *int64
	lastReviewed string
}

func rolledRetention(index int, items []memoryItem, children [][]int) *float64 {
	if len(children[index]) == 0 {
		return nodeRetention(items[index].mastery, items[index].stage, items[index].lastReviewed)
	}
	scores := make([]*float64, 0, len(children[index]))
	for _, child := range children[index] {
		scores = append(scores, rolledRetention(child, items, children))
	}
	return averageRetention(scores)
}

// progressFromMemory rolls child retention up to the roots and averages them.
func progressFromMemory(items []memoryItem) float64 {
	if len(items) == 0 {
		return 0
	}
	index := make(map[int64]int, len(items))
	for i, item := range items {
		index[item.id] = i
	}
	children := make([][]int, len(items))
	roots := make([]int, 0, len(items))
	for i, item := range items {
		if item.parentID != nil {
			if parent, ok := index[*item.parentID]; ok && parent != i {
				children[parent] = append(children[parent], i)
				continue
			}
		}
		roots = append(roots, i)
	}
	if len(roots) == 0 {
		for i := range items {
			roots = append(roots, i)
		}
	}
	scores := make([]*float64, 0, len(roots))
	for _, root := range roots {
		scores = append(scores, rolledRetention(root, items, children))
	}
	avg := averageRetention(scores)
	if avg == nil {
		return 0
	}
	return math.Max(0, math.Min(1, *avg))
}

// ---------------------------- subjects ------------------------------------

// StudySubject mirrors ZError's StudySubject.
type StudySubject struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	CreateTime  *string `json:"create_time"`
	NodeCount   int     `json:"node_count"`
	Progress    float64 `json:"progress"`
}

// StudyGraphNodeRow mirrors ZError's node row.
type StudyGraphNodeRow struct {
	ID             int64   `json:"id"`
	SubjectID      int64   `json:"subject_id"`
	NodeKey        string  `json:"node_key"`
	Name           string  `json:"name"`
	Summary        string  `json:"summary"`
	Mastery        int     `json:"mastery"`
	ParentID       *int64  `json:"parent_id"`
	SortOrder      int     `json:"sort_order"`
	ForgettingStage int    `json:"forgetting_stage"`
	LastReviewedAt *string `json:"last_reviewed_at"`
}

// StudyGraphEdgeRow mirrors ZError's edge row.
type StudyGraphEdgeRow struct {
	ID        int64  `json:"id"`
	SubjectID int64  `json:"subject_id"`
	FromID    int64  `json:"from_id"`
	ToID      int64  `json:"to_id"`
	Relation  string `json:"relation"`
}

// StudyGraphPayload is the whole graph for one subject.
type StudyGraphPayload struct {
	Subject StudySubject       `json:"subject"`
	Nodes   []StudyGraphNodeRow `json:"nodes"`
	Edges   []StudyGraphEdgeRow `json:"edges"`
}

func (d *DB) loadSubjectMemory(subjectID int64) ([]memoryItem, error) {
	rows, err := d.sql.Query(`SELECT Id, COALESCE(Mastery,0), COALESCE(ForgettingStage,0), ParentId, LastReviewedAt
		FROM StudyGraphNodes WHERE SubjectId = ?`, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]memoryItem, 0, 32)
	for rows.Next() {
		var (
			item     memoryItem
			parent   sql.NullInt64
			reviewed sql.NullString
		)
		if err := rows.Scan(&item.id, &item.mastery, &item.stage, &parent, &reviewed); err != nil {
			return nil, err
		}
		if parent.Valid {
			pid := parent.Int64
			item.parentID = &pid
		}
		item.lastReviewed = reviewed.String
		out = append(out, item)
	}
	return out, rows.Err()
}

// LoadStudySubject returns one subject with node count and progress.
func (d *DB) LoadStudySubject(subjectID int64) (*StudySubject, error) {
	var subject StudySubject
	err := d.sql.QueryRow(`SELECT s.Id, s.Name, COALESCE(s.Description,''), s.CreateTime
		FROM StudySubjects s WHERE s.Id = ?`, subjectID).
		Scan(&subject.ID, &subject.Name, &subject.Description, &subject.CreateTime)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrInvalid
		}
		return nil, err
	}
	memory, err := d.loadSubjectMemory(subjectID)
	if err != nil {
		return nil, err
	}
	subject.NodeCount = len(memory)
	subject.Progress = progressFromMemory(memory)
	return &subject, nil
}

// ListStudySubjects returns every subject with progress.
func (d *DB) ListStudySubjects() ([]StudySubject, error) {
	rows, err := d.sql.Query(`SELECT Id, Name, COALESCE(Description,''), CreateTime FROM StudySubjects ORDER BY Id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StudySubject, 0, 16)
	ids := make([]int64, 0, 16)
	for rows.Next() {
		var subject StudySubject
		if err := rows.Scan(&subject.ID, &subject.Name, &subject.Description, &subject.CreateTime); err != nil {
			return nil, err
		}
		out = append(out, subject)
		ids = append(ids, subject.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		memory, memErr := d.loadSubjectMemory(ids[i])
		if memErr != nil {
			return nil, memErr
		}
		out[i].NodeCount = len(memory)
		out[i].Progress = progressFromMemory(memory)
	}
	return out, nil
}

// CreateStudySubject inserts a subject and returns it.
func (d *DB) CreateStudySubject(name, description string) (*StudySubject, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, ErrInvalid
	}
	res, err := d.sql.Exec(`INSERT INTO StudySubjects (Name, Description, CreateTime)
		VALUES (?, ?, datetime('now'))`, trimmed, description)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return d.LoadStudySubject(id)
}

// RenameStudySubject updates the name and/or description.
func (d *DB) RenameStudySubject(id int64, name, description *string) (*StudySubject, error) {
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			return nil, ErrInvalid
		}
		if _, err := d.sql.Exec("UPDATE StudySubjects SET Name = ? WHERE Id = ?", trimmed, id); err != nil {
			return nil, err
		}
	}
	if description != nil {
		if _, err := d.sql.Exec("UPDATE StudySubjects SET Description = ? WHERE Id = ?", *description, id); err != nil {
			return nil, err
		}
	}
	return d.LoadStudySubject(id)
}

// DeleteStudySubject removes the subject with its graph and links.
func (d *DB) DeleteStudySubject(id int64) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM QuestionKnowledgeNodes WHERE NodeId IN
		(SELECT Id FROM StudyGraphNodes WHERE SubjectId = ?)`, id); err != nil {
		return err
	}
	for _, statement := range []string{
		"DELETE FROM StudyGraphEdges WHERE SubjectId = ?",
		"DELETE FROM StudyGraphNodes WHERE SubjectId = ?",
		"DELETE FROM StudyActivity WHERE SubjectId = ?",
		"DELETE FROM StudyTimelineSummary WHERE SubjectId = ?",
		"DELETE FROM StudySubjects WHERE Id = ?",
	} {
		if _, err := tx.Exec(statement, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetStudyGraph returns the full graph for one subject.
func (d *DB) GetStudyGraph(subjectID int64) (*StudyGraphPayload, error) {
	subject, err := d.LoadStudySubject(subjectID)
	if err != nil {
		return nil, err
	}
	nodeRows, err := d.sql.Query(`SELECT Id, SubjectId, NodeKey, Name, COALESCE(Summary,''),
		COALESCE(Mastery,0), ParentId, COALESCE(SortOrder,0), COALESCE(ForgettingStage,0), LastReviewedAt
		FROM StudyGraphNodes WHERE SubjectId = ? ORDER BY SortOrder, Id`, subjectID)
	if err != nil {
		return nil, err
	}
	nodes := make([]StudyGraphNodeRow, 0, 32)
	for nodeRows.Next() {
		var (
			node     StudyGraphNodeRow
			parent   sql.NullInt64
			reviewed sql.NullString
		)
		if err := nodeRows.Scan(&node.ID, &node.SubjectID, &node.NodeKey, &node.Name, &node.Summary,
			&node.Mastery, &parent, &node.SortOrder, &node.ForgettingStage, &reviewed); err != nil {
			nodeRows.Close()
			return nil, err
		}
		if parent.Valid {
			pid := parent.Int64
			node.ParentID = &pid
		}
		if reviewed.Valid {
			value := reviewed.String
			node.LastReviewedAt = &value
		}
		nodes = append(nodes, node)
	}
	nodeRows.Close()
	if err := nodeRows.Err(); err != nil {
		return nil, err
	}

	edgeRows, err := d.sql.Query(`SELECT Id, SubjectId, FromId, ToId, COALESCE(Relation,'')
		FROM StudyGraphEdges WHERE SubjectId = ? ORDER BY Id`, subjectID)
	if err != nil {
		return nil, err
	}
	defer edgeRows.Close()
	edges := make([]StudyGraphEdgeRow, 0, 16)
	for edgeRows.Next() {
		var edge StudyGraphEdgeRow
		if err := edgeRows.Scan(&edge.ID, &edge.SubjectID, &edge.FromID, &edge.ToID, &edge.Relation); err != nil {
			return nil, err
		}
		edges = append(edges, edge)
	}
	return &StudyGraphPayload{Subject: *subject, Nodes: nodes, Edges: edges}, nil
}

// ------------------------- question knowledge ----------------------------

// QuestionKnowledgeLink mirrors ZError's link row.
type QuestionKnowledgeLink struct {
	QuestionID int64 `json:"question_id"`
	NodeID     int64 `json:"node_id"`
}

// ListQuestionKnowledge returns node links for the given questions.
func (d *DB) ListQuestionKnowledge(questionIDs []int64) ([]QuestionKnowledgeLink, error) {
	if len(questionIDs) == 0 {
		return []QuestionKnowledgeLink{}, nil
	}
	placeholders := make([]string, len(questionIDs))
	args := make([]any, len(questionIDs))
	for i, id := range questionIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := d.sql.Query(`SELECT QuestionId, NodeId FROM QuestionKnowledgeNodes
		WHERE QuestionId IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]QuestionKnowledgeLink, 0, 16)
	for rows.Next() {
		var link QuestionKnowledgeLink
		if err := rows.Scan(&link.QuestionID, &link.NodeID); err != nil {
			return nil, err
		}
		out = append(out, link)
	}
	return out, rows.Err()
}

// LinkQuestionsToNode attaches questions to a knowledge node.
func (d *DB) LinkQuestionsToNode(questionIDs []int64, nodeID int64) (int, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	linked := 0
	for _, questionID := range questionIDs {
		if _, err := tx.Exec(`DELETE FROM QuestionKnowledgeNodes WHERE QuestionId = ?`, questionID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO QuestionKnowledgeNodes (QuestionId, NodeId) VALUES (?, ?)`,
			questionID, nodeID); err != nil {
			return 0, err
		}
		linked++
	}
	return linked, tx.Commit()
}

// UnlinkQuestionKnowledge detaches a question from one node or all nodes.
func (d *DB) UnlinkQuestionKnowledge(questionID int64, nodeID *int64) error {
	if nodeID != nil {
		_, err := d.sql.Exec(`DELETE FROM QuestionKnowledgeNodes WHERE QuestionId = ? AND NodeId = ?`,
			questionID, *nodeID)
		return err
	}
	_, err := d.sql.Exec(`DELETE FROM QuestionKnowledgeNodes WHERE QuestionId = ?`, questionID)
	return err
}

// ListNodeQuestions returns the question ids attached to a node.
func (d *DB) ListNodeQuestions(nodeID int64) ([]int64, error) {
	rows, err := d.sql.Query(`SELECT QuestionId FROM QuestionKnowledgeNodes WHERE NodeId = ?`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int64, 0, 16)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListSubjectQuestions returns every question linked to any node of a subject.
func (d *DB) ListSubjectQuestions(subjectID int64) ([]int64, error) {
	rows, err := d.sql.Query(`SELECT DISTINCT l.QuestionId
		FROM QuestionKnowledgeNodes l
		INNER JOIN StudyGraphNodes n ON n.Id = l.NodeId
		WHERE n.SubjectId = ?`, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int64, 0, 16)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}