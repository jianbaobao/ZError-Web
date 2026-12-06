package zdb

import (
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"
)

// Spaced-repetition writes and subject merge/split (batches B14/B15).

// ProgressUpdate is one entry of apply_study_progress.
type ProgressUpdate struct {
	ID             *int64   `json:"id"`
	Name           *string  `json:"name"`
	ForgettingStage *int    `json:"forgetting_stage"`
	LastReviewedAt *string  `json:"last_reviewed_at"`
	Mastery        *int     `json:"mastery"`
	Quality        *string  `json:"quality"`
	Kind           *string  `json:"kind"`
	Remembered     *bool    `json:"remembered"`
	DaysAgo        *float64 `json:"days_ago"`
}

func parseStudyQuality(raw *string) string {
	text := ""
	if raw != nil {
		text = strings.ToLower(strings.TrimSpace(*raw))
	}
	switch text {
	case "poor", "bad", "weak", "差", "生疏", "忘", "不会":
		return "poor"
	case "fair", "ok", "okay", "medium", "一般", "还行", "半对", "有印象":
		return "fair"
	default:
		return "good"
	}
}

func daysBetweenReviewed(from, to time.Time, ok bool) float64 {
	if !ok {
		return 0
	}
	secs := to.Sub(from).Seconds()
	if secs < 0 {
		secs = 0
	}
	return secs / 86400
}

// nextForgettingStage mirrors ZError's review scheduling.
func nextForgettingStage(prevStage int, prevReviewed string, remembered bool, at time.Time) int {
	hadReview := strings.TrimSpace(prevReviewed) != ""
	if !hadReview && clampStage(prevStage) <= 0 {
		return 0
	}
	from, ok := parseReviewedAt(prevReviewed)
	days := daysBetweenReviewed(from, at, ok)
	stage, _, retention := lapseForgetting(prevStage, days)
	if !remembered {
		return maxInt(stage-1, 0)
	}
	tooSoon := days < forgettingStrengthDays(prevStage)*0.35 && days < 0.75
	if tooSoon && retention >= 0.85 {
		return stage
	}
	if retention >= 0.3 {
		return minInt(stage+1, 6)
	}
	return maxInt(stage-1, 0)
}

// effectiveMastery derives the mastery shown for a stored node.
func effectiveMastery(stored, stage int, lastReviewed string) int {
	reviewed := strings.TrimSpace(lastReviewed)
	if stored == 0 && clampStage(stage) == 0 && reviewed == "" {
		return 0
	}
	lapsedStage, _, retention := lapseForgetting(stage, daysSinceReviewed(reviewed))
	base := stageBaseMastery(lapsedStage)
	switch {
	case retention >= 0.7:
		return base
	case retention >= 0.4:
		return maxInt(minInt(base, 2), 1)
	default:
		return 1
	}
}

func stageBaseMastery(stage int) int {
	switch clampStage(stage) {
	case 0:
		return 1
	case 1, 2, 3:
		return 2
	default:
		return 3
	}
}

// masteryForStage mirrors ZError's helper (stored mastery starts at 1).
func masteryForStage(stage int, lastReviewed string) int {
	return effectiveMastery(1, stage, lastReviewed)
}

// reviewedAtForQuality back-dates the review time for weak answers.
func reviewedAtForQuality(stage int, quality string, now time.Time) string {
	var target float64
	switch quality {
	case "poor":
		target = 0.4
	case "fair":
		target = 0.72
	default:
		return now.UTC().Format(time.RFC3339)
	}
	days := -math.Log(target) * math.Max(forgettingStrengthDays(stage), 0.25)
	return now.Add(-time.Duration(days * 86400 * float64(time.Second))).UTC().Format(time.RFC3339)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// resolveProgressNodeID finds the node either by id or by name.
func (d *DB) resolveProgressNodeID(subjectID int64, update ProgressUpdate) (int64, error) {
	if update.ID != nil && *update.ID > 0 {
		var count int
		if err := d.sql.QueryRow("SELECT COUNT(1) FROM StudyGraphNodes WHERE Id = ? AND SubjectId = ?",
			*update.ID, subjectID).Scan(&count); err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, fmt.Errorf("%w: 知识点 %d 不在该科目中", ErrInvalid, *update.ID)
		}
		return *update.ID, nil
	}
	name := ""
	if update.Name != nil {
		name = strings.TrimSpace(*update.Name)
	}
	if name == "" {
		return 0, fmt.Errorf("%w: 请提供 id 或 name", ErrInvalid)
	}
	rows, err := d.sql.Query("SELECT Id, Name FROM StudyGraphNodes WHERE SubjectId = ?", subjectID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	exact := make([]int64, 0, 2)
	fuzzy := make([]int64, 0, 2)
	for rows.Next() {
		var id int64
		var nodeName string
		if err := rows.Scan(&id, &nodeName); err != nil {
			return 0, err
		}
		switch {
		case nodeName == name:
			exact = append(exact, id)
		case strings.Contains(nodeName, name) || strings.Contains(name, nodeName):
			fuzzy = append(fuzzy, id)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return 0, fmt.Errorf("%w: 有多个同名知识点「%s」", ErrInvalid, name)
	}
	if len(fuzzy) == 1 && len([]rune(name)) >= 4 {
		return fuzzy[0], nil
	}
	if len(fuzzy) > 1 {
		return 0, fmt.Errorf("%w: 有多个知识点名称包含「%s」", ErrInvalid, name)
	}
	return 0, fmt.Errorf("%w: 找不到知识点「%s」", ErrInvalid, name)
}

// collapseActivityNames rolls child names up into their parent when every
// sibling was studied, mirroring ZError.
func (d *DB) collapseActivityNames(subjectID int64, names []string) []string {
	if len(names) < 2 {
		return names
	}
	rows, err := d.sql.Query("SELECT Id, Name, ParentId FROM StudyGraphNodes WHERE SubjectId = ?", subjectID)
	if err != nil {
		return names
	}
	defer rows.Close()
	nameOf := map[int64]string{}
	children := map[int64][]string{}
	for rows.Next() {
		var (
			id       int64
			name     string
			parentID sql.NullInt64
		)
		if err := rows.Scan(&id, &name, &parentID); err != nil {
			return names
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		nameOf[id] = name
		if parentID.Valid {
			children[parentID.Int64] = append(children[parentID.Int64], name)
		}
	}
	current := map[string]struct{}{}
	for _, item := range names {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			current[trimmed] = struct{}{}
		}
	}
	for changed := true; changed; {
		changed = false
		for parentID, kids := range children {
			parentName, ok := nameOf[parentID]
			if !ok || parentName == "" || len(kids) == 0 {
				continue
			}
			all := true
			for _, kid := range kids {
				if _, present := current[kid]; !present {
					all = false
					break
				}
			}
			if !all {
				continue
			}
			for _, kid := range kids {
				delete(current, kid)
			}
			current[parentName] = struct{}{}
			changed = true
		}
	}
	ordered := make([]string, 0, len(current))
	for _, item := range names {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			if _, ok := current[trimmed]; ok {
				ordered = append(ordered, trimmed)
				delete(current, trimmed)
			}
		}
	}
	rest := make([]string, 0, len(current))
	for name := range current {
		rest = append(rest, name)
	}
	// Keep the leftover order stable.
	for i := 0; i < len(rest); i++ {
		for j := i + 1; j < len(rest); j++ {
			if rest[j] < rest[i] {
				rest[i], rest[j] = rest[j], rest[i]
			}
		}
	}
	return append(ordered, rest...)
}

// ApplyStudyProgress writes review results back to the graph.
func (d *DB) ApplyStudyProgress(subjectID int64, updates []ProgressUpdate) (*StudyGraphPayload, error) {
	if len(updates) == 0 {
		return nil, fmt.Errorf("%w: 没有要写入的掌握度", ErrInvalid)
	}
	if len(updates) > 24 {
		return nil, fmt.Errorf("%w: 一次不要超过 24 个知识点", ErrInvalid)
	}
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	learned := make([]string, 0, len(updates))
	reviewed := make([]string, 0, len(updates))
	now := time.Now().UTC()

	for _, item := range updates {
		resolved, err := d.resolveProgressNodeID(subjectID, item)
		if err != nil {
			return nil, err
		}
		var (
			prevStage    int
			prevReviewed sql.NullString
			name         string
		)
		if scanErr := tx.QueryRow(`SELECT COALESCE(ForgettingStage,0), LastReviewedAt, Name
			FROM StudyGraphNodes WHERE Id = ?`, resolved).
			Scan(&prevStage, &prevReviewed, &name); scanErr != nil && scanErr != sql.ErrNoRows {
			return nil, scanErr
		}
		quality := parseStudyQuality(item.Quality)
		hadReview := strings.TrimSpace(prevReviewed.String) != ""

		remembered := true
		if item.Remembered != nil {
			remembered = *item.Remembered
		} else if item.Quality != nil && strings.TrimSpace(*item.Quality) != "" {
			remembered = quality != "poor"
		} else if item.ForgettingStage != nil {
			remembered = clampStage(*item.ForgettingStage) >= prevStage
		}

		stage := nextForgettingStage(prevStage, prevReviewed.String, remembered, now)

		reviewedAt := ""
		if item.LastReviewedAt != nil {
			reviewedAt = strings.TrimSpace(*item.LastReviewedAt)
		}
		if reviewedAt == "" {
			if item.Quality == nil && item.DaysAgo != nil && *item.DaysAgo > 0.05 {
				reviewedAt = now.Add(-time.Duration(*item.DaysAgo * 86400 * float64(time.Second))).
					UTC().Format(time.RFC3339)
			} else {
				reviewedAt = reviewedAtForQuality(stage, quality, now)
			}
		}

		var childCount int
		if err := tx.QueryRow("SELECT COUNT(1) FROM StudyGraphNodes WHERE ParentId = ?", resolved).
			Scan(&childCount); err != nil {
			return nil, err
		}
		if childCount > 0 {
			continue
		}

		mastery := 0
		if item.Mastery != nil {
			mastery = clampMastery(*item.Mastery)
		} else {
			mastery = masteryForStage(stage, reviewedAt)
		}
		if _, err := tx.Exec(`UPDATE StudyGraphNodes
			SET Mastery = ?, ForgettingStage = ?, LastReviewedAt = ? WHERE Id = ?`,
			mastery, stage, reviewedAt, resolved); err != nil {
			return nil, err
		}
		if name == "" {
			continue
		}
		kind := ""
		if item.Kind != nil {
			kind = strings.ToLower(strings.TrimSpace(*item.Kind))
		}
		if kind == "learn" || (!hadReview && prevStage <= 0) {
			learned = append(learned, name)
		} else {
			reviewed = append(reviewed, name)
		}
	}

	learned = d.collapseActivityNames(subjectID, learned)
	reviewed = d.collapseActivityNames(subjectID, reviewed)
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	if err := d.InsertStudyActivity(subjectID, "learn", learned, 0, 0); err != nil {
		return nil, err
	}
	if err := d.InsertStudyActivity(subjectID, "review", reviewed, 0, 0); err != nil {
		return nil, err
	}
	return d.GetStudyGraph(subjectID)
}

// ------------------------ merge / split -----------------------------------

// SplitPart is one output subject when splitting a subject.
type SplitPart struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	NodeIDs     []int64 `json:"node_ids"`
}

// collectNodeSubtree returns the given nodes plus all descendants.
func (d *DB) collectNodeSubtree(tx *sql.Tx, subjectID int64, roots []int64) (map[int64]struct{}, error) {
	rows, err := tx.Query("SELECT Id, ParentId FROM StudyGraphNodes WHERE SubjectId = ?", subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	children := map[int64][]int64{}
	for rows.Next() {
		var (
			id       int64
			parentID sql.NullInt64
		)
		if err := rows.Scan(&id, &parentID); err != nil {
			return nil, err
		}
		if parentID.Valid {
			children[parentID.Int64] = append(children[parentID.Int64], id)
		}
	}
	collected := map[int64]struct{}{}
	stack := append([]int64{}, roots...)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, seen := collected[id]; seen {
			continue
		}
		collected[id] = struct{}{}
		stack = append(stack, children[id]...)
	}
	return collected, nil
}

// MergeStudySubjects folds the source subjects into the target.
func (d *DB) MergeStudySubjects(targetID int64, sourceIDs []int64) (*StudySubject, error) {
	if _, err := d.LoadStudySubject(targetID); err != nil {
		return nil, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, sourceID := range sourceIDs {
		if sourceID == targetID {
			continue
		}
		oldToNew := map[int64]int64{}
		// Two passes: insert all nodes first, then fix parents.
		type pending struct {
			newID    int64
			parentID sql.NullInt64
		}
		inserted := make([]pending, 0, 32)
		rows2, err := tx.Query(`SELECT Id, NodeKey, Name, COALESCE(Summary,''), COALESCE(Mastery,0),
			ParentId, COALESCE(ForgettingStage,0), LastReviewedAt
			FROM StudyGraphNodes WHERE SubjectId = ? ORDER BY SortOrder, Id`, sourceID)
		if err != nil {
			return nil, err
		}
		for rows2.Next() {
			var (
				oldID    int64
				key      string
				name     string
				summary  string
				mastery  int
				parentID sql.NullInt64
				stage    int
				reviewed sql.NullString
			)
			if err := rows2.Scan(&oldID, &key, &name, &summary, &mastery, &parentID, &stage, &reviewed); err != nil {
				rows2.Close()
				return nil, err
			}
			uniqueKey, err := d.uniqueNodeKey(tx, targetID, key)
			if err != nil {
				rows2.Close()
				return nil, err
			}
			var reviewedVal any
			if reviewed.Valid {
				reviewedVal = reviewed.String
			}
			res, err := tx.Exec(`INSERT INTO StudyGraphNodes
				(SubjectId, NodeKey, Name, Summary, Mastery, ParentId, SortOrder, ForgettingStage, LastReviewedAt)
				VALUES (?, ?, ?, ?, ?, NULL, 0, ?, ?)`,
				targetID, uniqueKey, name, summary, mastery, stage, reviewedVal)
			if err != nil {
				rows2.Close()
				return nil, err
			}
			newID, err := res.LastInsertId()
			if err != nil {
				rows2.Close()
				return nil, err
			}
			oldToNew[oldID] = newID
			inserted = append(inserted, pending{newID: newID, parentID: parentID})
		}
		rows2.Close()
		for _, item := range inserted {
			if !item.parentID.Valid {
				continue
			}
			if newParent, ok := oldToNew[item.parentID.Int64]; ok {
				if _, err := tx.Exec("UPDATE StudyGraphNodes SET ParentId = ? WHERE Id = ?",
					newParent, item.newID); err != nil {
					return nil, err
				}
			}
		}
		for oldID, newID := range oldToNew {
			if _, err := tx.Exec(`UPDATE QuestionKnowledgeNodes SET NodeId = ? WHERE NodeId = ?`,
				newID, oldID); err != nil {
				return nil, err
			}
		}
		for _, statement := range []string{
			"DELETE FROM StudyGraphEdges WHERE SubjectId = ?",
			"DELETE FROM StudyActivity WHERE SubjectId = ?",
			"DELETE FROM StudyTimelineSummary WHERE SubjectId = ?",
			"DELETE FROM StudySubjects WHERE Id = ?",
		} {
			if _, err := tx.Exec(statement, sourceID); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec("DELETE FROM StudyGraphNodes WHERE SubjectId = ?", sourceID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.LoadStudySubject(targetID)
}

// uniqueNodeKey finds a free node key in the target subject.
func (d *DB) uniqueNodeKey(tx *sql.Tx, subjectID int64, base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "n"
	}
	key := base
	for suffix := 2; ; suffix++ {
		var count int
		if err := tx.QueryRow("SELECT COUNT(1) FROM StudyGraphNodes WHERE SubjectId = ? AND NodeKey = ?",
			subjectID, key).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return key, nil
		}
		key = fmt.Sprintf("%s_%d", base, suffix)
	}
}

// SplitStudySubject moves the listed nodes into new subjects.
func (d *DB) SplitStudySubject(subjectID int64, parts []SplitPart) (*StudySubject, error) {
	original, err := d.LoadStudySubject(subjectID)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 没有要拆分的部分", ErrInvalid)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, part := range parts {
		name := strings.TrimSpace(part.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: 拆分后的科目名不能为空", ErrInvalid)
		}
		description := ""
		if part.Description != nil {
			description = *part.Description
		}
		res, err := tx.Exec(`INSERT INTO StudySubjects (Name, Description, CreateTime)
			VALUES (?, ?, ?)`, name, description, time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			return nil, err
		}
		newSubjectID, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		subtree, err := d.collectNodeSubtree(tx, subjectID, part.NodeIDs)
		if err != nil {
			return nil, err
		}
		if len(subtree) == 0 {
			continue
		}
		ids := make([]int64, 0, len(subtree))
		for id := range subtree {
			ids = append(ids, id)
		}
		placeholders := strings.Repeat("?,", len(ids))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(ids))
		for _, id := range ids {
			args = append(args, id)
		}
		if _, err := tx.Exec("UPDATE StudyGraphNodes SET SubjectId = ? WHERE Id IN ("+placeholders+")",
			append([]any{newSubjectID}, args...)...); err != nil {
			return nil, err
		}
		// Clear parents that stayed behind.
		if _, err := tx.Exec("UPDATE StudyGraphNodes SET ParentId = NULL WHERE SubjectId = ? AND ParentId IS NOT NULL AND ParentId NOT IN ("+placeholders+")",
			append([]any{newSubjectID}, args...)...); err != nil {
			return nil, err
		}
	}
	// Drop the original subject when it has no nodes left.
	var remaining int
	if err := tx.QueryRow("SELECT COUNT(1) FROM StudyGraphNodes WHERE SubjectId = ?", subjectID).
		Scan(&remaining); err != nil {
		return nil, err
	}
	if remaining == 0 {
		for _, statement := range []string{
			"DELETE FROM StudyGraphEdges WHERE SubjectId = ?",
			"DELETE FROM StudyActivity WHERE SubjectId = ?",
			"DELETE FROM StudyTimelineSummary WHERE SubjectId = ?",
			"DELETE FROM StudySubjects WHERE Id = ?",
		} {
			if _, err := tx.Exec(statement, subjectID); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return original, nil
}