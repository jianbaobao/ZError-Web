package zdb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Graph editing and activity reading (phase B, batches B12/B13).

// NodeInput is one node coming from the UI when writing a graph.
type NodeInput struct {
	Key       *string `json:"key"`
	Name      string  `json:"name"`
	Summary   *string `json:"summary"`
	ParentKey *string `json:"parent_key"`
	Mastery   *int    `json:"mastery"`
}

// EdgeInput links two nodes by their keys.
type EdgeInput struct {
	FromKey  string  `json:"from_key"`
	ToKey    string  `json:"to_key"`
	Relation *string `json:"relation"`
}

// NodePatch updates an existing node.
type NodePatch struct {
	ID              int64   `json:"id"`
	Name            *string `json:"name"`
	Summary         *string `json:"summary"`
	Mastery         *int    `json:"mastery"`
	ParentID        *int64  `json:"parent_id"`
	ForgettingStage *int    `json:"forgetting_stage"`
	SortOrder       *int    `json:"sort_order"`
}

// MaxNodesPerWrite mirrors ZError's per-call cap.
const MaxNodesPerWrite = 60

// insertNodes writes the node list and returns key -> id.
func (d *DB) insertNodes(tx *sql.Tx, subjectID int64, nodes []NodeInput, startOrder int, existing map[string]int64) (map[string]int64, error) {
	if len(nodes) > MaxNodesPerWrite {
		return nil, fmt.Errorf("%w: 一次不要超过 %d 个知识点", ErrInvalid, MaxNodesPerWrite)
	}
	newKeys := map[string]int64{}
	nameToKey := map[string]string{}
	finalKeys := make([]string, len(nodes))

	for i, node := range nodes {
		name := strings.TrimSpace(node.Name)
		if name == "" {
			continue
		}
		base := ""
		if node.Key != nil {
			base = strings.TrimSpace(*node.Key)
		}
		if base == "" {
			base = fmt.Sprintf("n%d", startOrder+i+1)
		}
		key := base
		for suffix := 2; ; suffix++ {
			if _, taken := existing[key]; !taken {
				if _, taken := newKeys[key]; !taken {
					break
				}
			}
			key = fmt.Sprintf("%s_%d", base, suffix)
		}
		mastery := 0
		if node.Mastery != nil {
			mastery = clampMastery(*node.Mastery)
		}
		summary := ""
		if node.Summary != nil {
			summary = *node.Summary
		}
		res, err := tx.Exec(`INSERT INTO StudyGraphNodes
			(SubjectId, NodeKey, Name, Summary, Mastery, ParentId, SortOrder, ForgettingStage, LastReviewedAt)
			VALUES (?, ?, ?, ?, ?, NULL, ?, 0, NULL)`,
			subjectID, key, name, summary, mastery, startOrder+i)
		if err != nil {
			return nil, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		newKeys[key] = id
		existing[key] = id
		if _, seen := nameToKey[name]; !seen {
			nameToKey[name] = key
		}
		finalKeys[i] = key
	}

	for i, node := range nodes {
		childKey := finalKeys[i]
		if childKey == "" || node.ParentKey == nil {
			continue
		}
		parentRaw := strings.TrimSpace(*node.ParentKey)
		if parentRaw == "" || parentRaw == childKey {
			continue
		}
		parentKey := parentRaw
		if _, ok := existing[parentKey]; !ok {
			mapped, ok := nameToKey[parentRaw]
			if !ok {
				continue
			}
			parentKey = mapped
		}
		childID, ok := existing[childKey]
		if !ok {
			continue
		}
		parentID, ok := existing[parentKey]
		if !ok {
			continue
		}
		if _, err := tx.Exec("UPDATE StudyGraphNodes SET ParentId = ? WHERE Id = ?", parentID, childID); err != nil {
			return nil, err
		}
	}
	return newKeys, nil
}

// SetStudyGraph replaces a subject's whole graph.
func (d *DB) SetStudyGraph(subjectID int64, nodes []NodeInput, edges []EdgeInput) (*StudyGraphPayload, error) {
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec("DELETE FROM StudyGraphEdges WHERE SubjectId = ?", subjectID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM QuestionKnowledgeNodes WHERE NodeId IN
		(SELECT Id FROM StudyGraphNodes WHERE SubjectId = ?)`, subjectID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("DELETE FROM StudyGraphNodes WHERE SubjectId = ?", subjectID); err != nil {
		return nil, err
	}
	keyToID, err := d.insertNodes(tx, subjectID, nodes, 0, map[string]int64{})
	if err != nil {
		return nil, err
	}
	for _, edge := range edges {
		fromID, ok := keyToID[strings.TrimSpace(edge.FromKey)]
		if !ok {
			return nil, fmt.Errorf("%w: 边的起点「%s」不存在", ErrInvalid, edge.FromKey)
		}
		toID, ok := keyToID[strings.TrimSpace(edge.ToKey)]
		if !ok {
			return nil, fmt.Errorf("%w: 边的终点「%s」不存在", ErrInvalid, edge.ToKey)
		}
		if fromID == toID {
			continue
		}
		relation := ""
		if edge.Relation != nil {
			relation = *edge.Relation
		}
		if _, err := tx.Exec(`INSERT INTO StudyGraphEdges (SubjectId, FromId, ToId, Relation)
			VALUES (?, ?, ?, ?)`, subjectID, fromID, toID, relation); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetStudyGraph(subjectID)
}

// PatchStudyGraph applies incremental changes.
func (d *DB) PatchStudyGraph(subjectID int64, add []NodeInput, update []NodePatch, removeIDs []int64) (*StudyGraphPayload, error) {
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	existing := map[string]int64{}
	rows, err := tx.Query("SELECT NodeKey, Id FROM StudyGraphNodes WHERE SubjectId = ?", subjectID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var key string
		var id int64
		if err := rows.Scan(&key, &id); err != nil {
			rows.Close()
			return nil, err
		}
		existing[key] = id
	}
	rows.Close()

	if len(add) > 0 {
		startOrder := len(existing)
		if _, err := d.insertNodes(tx, subjectID, add, startOrder, existing); err != nil {
			return nil, err
		}
	}

	for _, patch := range update {
		sets := make([]string, 0, 6)
		args := make([]any, 0, 7)
		if patch.Name != nil {
			sets = append(sets, "Name = ?")
			args = append(args, strings.TrimSpace(*patch.Name))
		}
		if patch.Summary != nil {
			sets = append(sets, "Summary = ?")
			args = append(args, *patch.Summary)
		}
		if patch.Mastery != nil {
			sets = append(sets, "Mastery = ?")
			args = append(args, clampMastery(*patch.Mastery))
		}
		if patch.SortOrder != nil {
			sets = append(sets, "SortOrder = ?")
			args = append(args, *patch.SortOrder)
		}
		if patch.ForgettingStage != nil {
			sets = append(sets, "ForgettingStage = ?")
			args = append(args, clampStage(*patch.ForgettingStage))
		}
		if patch.ParentID != nil {
			sets = append(sets, "ParentId = ?")
			if *patch.ParentID == 0 {
				args = append(args, nil)
			} else {
				args = append(args, *patch.ParentID)
			}
		}
		if len(sets) == 0 {
			continue
		}
		args = append(args, patch.ID, subjectID)
		if _, err := tx.Exec("UPDATE StudyGraphNodes SET "+strings.Join(sets, ", ")+
			" WHERE Id = ? AND SubjectId = ?", args...); err != nil {
			return nil, err
		}
	}

	if len(removeIDs) > 0 {
		placeholders := make([]string, len(removeIDs))
		args := make([]any, len(removeIDs)+1)
		args[0] = subjectID
		for i, id := range removeIDs {
			placeholders[i] = "?"
			args[i+1] = id
		}
		inList := strings.Join(placeholders, ",")
		if _, err := tx.Exec("DELETE FROM QuestionKnowledgeNodes WHERE NodeId IN ("+inList+")", args[1:]...); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("DELETE FROM StudyGraphEdges WHERE SubjectId = ? AND (FromId IN ("+inList+") OR ToId IN ("+inList+"))",
			append([]any{subjectID}, append(args[1:], args[1:]...)...)...); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("UPDATE StudyGraphNodes SET ParentId = NULL WHERE SubjectId = ? AND ParentId IN ("+inList+")",
			append([]any{subjectID}, args[1:]...)...); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("DELETE FROM StudyGraphNodes WHERE SubjectId = ? AND Id IN ("+inList+")",
			append([]any{subjectID}, args[1:]...)...); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetStudyGraph(subjectID)
}

// --------------------------- activity ------------------------------------

// StudyActivity mirrors ZError's activity row.
type StudyActivity struct {
	ID            int64    `json:"id"`
	SubjectID     int64    `json:"subject_id"`
	Kind          string   `json:"kind"`
	Names         []string `json:"names"`
	QuestionCount int      `json:"question_count"`
	CorrectCount  int      `json:"correct_count"`
	CreateTime    string   `json:"create_time"`
}

// StudyHeatmapPoint mirrors ZError's heatmap point.
type StudyHeatmapPoint struct {
	Names      []string `json:"names"`
	CreateTime string   `json:"create_time"`
}

// StudyTimelineSummary mirrors ZError's timeline summary row.
type StudyTimelineSummary struct {
	ID               int64  `json:"id"`
	SubjectID        int64  `json:"subject_id"`
	Text             string `json:"text"`
	StartTime        string `json:"start_time"`
	EndTime          string `json:"end_time"`
	CoveredThroughID int64  `json:"covered_through_id"`
	ActivityCount    int    `json:"activity_count"`
	CreateTime       string `json:"create_time"`
}

// parseActivityNames reads the JSON array stored in the Names column.
func parseActivityNames(raw string) []string {
	text := strings.TrimSpace(raw)
	if text == "" || text == "null" {
		return []string{}
	}
	var names []string
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		return []string{}
	}
	sort.SliceStable(names, func(i, j int) bool { return false })
	return names
}

// ListStudyActivity returns recent activity rows for a subject.
func (d *DB) ListStudyActivity(subjectID int64, limit int) ([]StudyActivity, error) {
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 80
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := d.sql.Query(`SELECT Id, SubjectId, Kind, COALESCE(Names,'[]'),
		COALESCE(QuestionCount,0), COALESCE(CorrectCount,0), CreateTime
		FROM StudyActivity WHERE SubjectId = ?
		ORDER BY datetime(CreateTime) DESC, Id DESC LIMIT ?`, subjectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StudyActivity, 0, 32)
	for rows.Next() {
		var (
			item  StudyActivity
			names string
		)
		if err := rows.Scan(&item.ID, &item.SubjectID, &item.Kind, &names,
			&item.QuestionCount, &item.CorrectCount, &item.CreateTime); err != nil {
			return nil, err
		}
		item.Names = parseActivityNames(names)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListStudyHeatmap returns learn/review activity points for the heatmap.
func (d *DB) ListStudyHeatmap(subjectID int64) ([]StudyHeatmapPoint, error) {
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	rows, err := d.sql.Query(`SELECT COALESCE(Names,'[]'), CreateTime
		FROM StudyActivity WHERE SubjectId = ? AND Kind IN ('learn','review')
		ORDER BY datetime(CreateTime) DESC LIMIT 8000`, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StudyHeatmapPoint, 0, 64)
	for rows.Next() {
		var (
			point StudyHeatmapPoint
			names string
		)
		if err := rows.Scan(&names, &point.CreateTime); err != nil {
			return nil, err
		}
		point.Names = parseActivityNames(names)
		out = append(out, point)
	}
	return out, rows.Err()
}

// ListStudyTimelineSummaries returns the newest summaries for a subject.
func (d *DB) ListStudyTimelineSummaries(subjectID int64, limit int) ([]StudyTimelineSummary, error) {
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	rows, err := d.sql.Query(`SELECT Id, SubjectId, Text, StartTime, EndTime,
		CoveredThroughId, COALESCE(ActivityCount,0), CreateTime
		FROM StudyTimelineSummary WHERE SubjectId = ?
		ORDER BY Id DESC LIMIT ?`, subjectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StudyTimelineSummary, 0, 16)
	for rows.Next() {
		var item StudyTimelineSummary
		if err := rows.Scan(&item.ID, &item.SubjectID, &item.Text, &item.StartTime, &item.EndTime,
			&item.CoveredThroughID, &item.ActivityCount, &item.CreateTime); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// InsertStudyActivity records one activity row. Like ZError it skips empty
// non-practice rows and stores the timestamp as RFC3339 UTC.
func (d *DB) InsertStudyActivity(subjectID int64, kind string, names []string, questionCount, correctCount int) error {
	if kind != "practice" && len(names) == 0 {
		return nil
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`INSERT INTO StudyActivity
		(SubjectId, Kind, Names, QuestionCount, CorrectCount, CreateTime)
		VALUES (?, ?, ?, ?, ?, ?)`,
		subjectID, kind, string(encoded), questionCount, correctCount,
		time.Now().UTC().Format(time.RFC3339))
	return err
}
// ListStudyActivityBetween filters activity by an epoch-millisecond window.
func (d *DB) ListStudyActivityBetween(subjectID, startMS, endMS int64) ([]StudyActivity, error) {
	if startMS >= endMS {
		return []StudyActivity{}, nil
	}
	if _, err := d.LoadStudySubject(subjectID); err != nil {
		return nil, err
	}
	start := time.UnixMilli(startMS).UTC().Format(time.RFC3339)
	end := time.UnixMilli(endMS).UTC().Format(time.RFC3339)
	rows, err := d.sql.Query(`SELECT Id, SubjectId, Kind, COALESCE(Names,'[]'),
		COALESCE(QuestionCount,0), COALESCE(CorrectCount,0), CreateTime
		FROM StudyActivity WHERE SubjectId = ? AND datetime(CreateTime) >= datetime(?)
		  AND datetime(CreateTime) <= datetime(?)
		ORDER BY datetime(CreateTime) ASC, Id ASC`, subjectID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StudyActivity, 0, 32)
	for rows.Next() {
		var (
			item  StudyActivity
			names string
		)
		if err := rows.Scan(&item.ID, &item.SubjectID, &item.Kind, &names,
			&item.QuestionCount, &item.CorrectCount, &item.CreateTime); err != nil {
			return nil, err
		}
		item.Names = parseActivityNames(names)
		out = append(out, item)
	}
	return out, rows.Err()
}