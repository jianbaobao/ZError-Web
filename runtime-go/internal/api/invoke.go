package api

import (
	"encoding/json"
	"fmt"

	"zerror-fnos/internal/zdb"
)

// dispatch routes one command to the matching zdb method. Every handler returns
// the same shape ZError's Rust command returns.
func dispatch(h *Handler, db *zdb.DB, cmd string, a map[string]any) (any, error) {
	if result, handled, err := dispatchBrowser(h.browser, cmd, a); handled {
		return result, err
	}
	switch cmd {
	// ---- folders ----
	case "get_folders":
		return db.GetFoldersJSON()
	case "add_folder":
		return db.AddFolder(str(a, "name"), i64(a, "parent_id", 0))
	case "rename_folder":
		if err := db.RenameFolder(i64(a, "id", 0), str(a, "new_name")); err != nil {
			return nil, err
		}
		return nil, nil
	case "delete_folder":
		return nil, db.DeleteFolderEx(i64(a, "id", 0), boolv(a, "delete_questions", false))
	case "move_folder":
		return nil, db.MoveFolder(i64(a, "id", 0), i64(a, "parent_id", 0))
	case "get_folder_path":
		return db.GetFolderPath(i64(a, "folder_id", 0))
	case "get_folder_stats":
		return db.GetFolderStats()
	case "get_folder_question_count":
		return db.FolderQuestionCount(i64(a, "folder_id", 0))

	// ---- questions: read ----
	case "get_ai_responses":
		return db.GetAIResponses(optI64(a, "folder_id"))
	case "get_paginated_questions":
		return db.GetPaginatedQuestions(zdb.PaginatedQuery{
			FolderID:          optI64(a, "folder_id"),
			PendingCorrection: boolv(a, "pending_correction_only", false),
			Page:              int(i64(a, "page", 1)),
			PageSize:          int(i64(a, "page_size", 50)),
			SortOrder:         str(a, "sort_order"),
			Importance:        optInt(a, "importance"),
			Mastery:           optInt(a, "mastery"),
			Difficulty:        optInt(a, "difficulty"),
		})
	case "get_questions_recursive":
		return db.GetQuestionsRecursive(i64(a, "folder_id", 0))
	case "get_pending_correction_questions":
		return db.PendingQuestions()
	case "get_pending_correction_question_count":
		return db.PendingCount()
	case "get_questions_by_ids":
		return db.GetQuestionsByIDs(i64slice(a, "ids"))
	case "get_question_metric_stats":
		return db.GetMetricStats(optI64(a, "folder_id"), boolv(a, "pending_correction_only", false))
	case "search_questions_fuzzy":
		res, err := db.SearchQuestions(str(a, "keyword"), optI64(a, "folder_id"),
			boolv(a, "pending_correction_only", false), 1, 100000, false)
		if err != nil {
			return nil, err
		}
		return res.Items, nil
	case "search_questions_page":
		return db.SearchQuestions(str(a, "keyword"), optI64(a, "folder_id"),
			boolv(a, "pending_correction_only", false),
			int(i64(a, "page", 1)), int(i64(a, "page_size", 50)),
			str(a, "sort_order") == "asc")

	// ---- questions: write ----
	case "add_question":
		row, err := db.AddQuestionFull(
			str(a, "content"), optStr(a, "options"), optStr(a, "answer"), optStr(a, "question_type"),
			i64(a, "folder_id", 0), boolv(a, "is_ai", false),
			int(i64(a, "importance", 0)), int(i64(a, "mastery", 0)), int(i64(a, "difficulty", 0)),
		)
		if err != nil {
			return nil, err
		}
		return row, nil
	case "update_question":
		return nil, db.UpdateQuestionPatch(i64(a, "id", 0), a)
	case "delete_question":
		return nil, db.DeleteQuestion(i64(a, "id", 0))
	case "delete_questions":
		return nil, db.DeleteQuestions(i64slice(a, "ids"))
	case "clear_folder_questions":
		return nil, db.ClearFolderQuestions(i64(a, "id", 0))
	case "set_question_pending_correction":
		return nil, db.SetPending(i64(a, "id", 0), boolv(a, "pending", false))
	case "move_question":
		return nil, db.MoveQuestion(i64(a, "question_id", 0), i64(a, "target_folder_id", 0))
	case "copy_question":
		return nil, db.CopyQuestion(i64(a, "question_id", 0), i64(a, "target_folder_id", 0))

	// ---- web 兼容占位 ----
	//
	// 这些命令依赖桌面端特有的能力（加密 vault、内嵌浏览器、学习图谱、
	// CLI 桥），在纯 Web 环境下没有对等实现。返回类型正确的空值，
	// 让界面按「未配置」处理，而不是弹错误。
	case "greet":
		return "", nil
	case "cli_connect", "cli_disconnect":
		return nil, nil
	case "read_config":
		return h.readDocumentText("app_settings")
	case "read_model_config":
		return h.readDocumentText("model_settings")
	case "read_auth":
		return h.readDocumentText("auth")
	case "write_config":
		return nil, h.writeDocumentText("app_settings", str(a, "content"))
	case "write_model_config":
		return nil, h.writeDocumentText("model_settings", str(a, "content"))
	case "write_auth":
		return nil, h.writeDocumentText("auth", str(a, "content"))
	case "secure_document_read":
		return h.readDocument(str(a, "name"))
	case "secure_document_write":
		return h.writeDocument(str(a, "name"), a["value"])
	case "secure_redact":
		return a["value"], nil
	case "secure_api_key_length":
		return h.apiKeyLength(str(a, "reference")), nil
	case "secure_cleanup_legacy":
		return nil, nil
	case "list_study_subjects", "get_study_subjects":
		return db.ListStudySubjects()
	case "create_study_subject":
		return db.CreateStudySubject(str(a, "name"), str(a, "description"))
	case "rename_study_subject":
		return db.RenameStudySubject(i64(a, "id", 0), optStr(a, "name"), optStr(a, "description"))
	case "delete_study_subject":
		if err := db.DeleteStudySubject(i64(a, "id", 0)); err != nil {
			return nil, err
		}
		return nil, nil
	case "get_study_graph":
		return db.GetStudyGraph(i64(a, "subject_id", 0))
	case "set_study_graph":
		return db.SetStudyGraph(i64(a, "subject_id", 0),
			nodeInputs(a["nodes"]), edgeInputs(a["edges"]))
	case "patch_study_graph":
		return db.PatchStudyGraph(i64(a, "subject_id", 0),
			nodeInputs(a["add"]), nodePatches(a["update"]), i64slice(a, "remove_ids"))
	case "list_study_activity":
		return db.ListStudyActivity(i64(a, "subject_id", 0), int(i64(a, "limit", 0)))
	case "list_study_heatmap":
		return db.ListStudyHeatmap(i64(a, "subject_id", 0))
	case "list_study_timeline_summaries":
		return db.ListStudyTimelineSummaries(i64(a, "subject_id", 0), int(i64(a, "limit", 0)))
	case "list_study_activity_between":
		return db.ListStudyActivityBetween(i64(a, "subject_id", 0), i64(a, "start_ms", 0), i64(a, "end_ms", 0))
	case "apply_study_progress":
		return db.ApplyStudyProgress(i64(a, "subject_id", 0), progressUpdates(a["updates"]))
	case "merge_study_subjects":
		return db.MergeStudySubjects(i64(a, "target_id", 0), i64slice(a, "source_ids"))
	case "split_study_subject":
		return db.SplitStudySubject(i64(a, "subject_id", 0), splitParts(a["parts"]))
	case "list_question_knowledge":
		return db.ListQuestionKnowledge(i64slice(a, "question_ids"))
	case "link_questions_to_node":
		return db.LinkQuestionsToNode(i64slice(a, "question_ids"), i64(a, "node_id", 0))
	case "unlink_question_knowledge":
		return nil, db.UnlinkQuestionKnowledge(i64(a, "question_id", 0), optI64(a, "node_id"))
	case "list_node_questions":
		return db.ListNodeQuestions(i64(a, "node_id", 0))
	case "list_subject_questions":
		return db.ListSubjectQuestions(i64(a, "subject_id", 0))
	case "get_request_logs":
		return db.LoadRequestLogs(int(i64(a, "limit", 0)))
	case "clear_request_logs":
		if err := db.ClearRequestLogs(); err != nil {
			return nil, err
		}
		return "ok", nil
	case "get_daily_request_counts":
		return db.DailyRequestCounts()
	case "get_server_status":
		if h.ocs == nil {
			return map[string]any{"running": false, "port": nil, "url": nil}, nil
		}
		return h.ocs.Status(), nil
	case "stop_server":
		if h.ocs == nil {
			return map[string]any{"running": false, "port": nil, "url": nil}, nil
		}
		return h.ocs.Stop(), nil
	case "start_server":
		if h.ocs == nil {
			return nil, fmt.Errorf("%w: OCS 服务不可用", zdb.ErrInvalid)
		}
		port := int(i64(a, "port", 3000))
		return h.ocs.Start(port)

	default:
		return nil, fmt.Errorf("%w: 未实现命令 %s", zdb.ErrInvalid, cmd)
	}
}

// ---- argument helpers ----

func str(a map[string]any, key string) string {
	if v, ok := a[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func optStr(a map[string]any, key string) *string {
	if v, ok := a[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			return &s
		}
	}
	return nil
}

func i64(a map[string]any, key string, def int64) int64 {
	if v, ok := a[key]; ok && v != nil {
		return toI64(v, def)
	}
	return def
}

func optI64(a map[string]any, key string) *int64 {
	if v, ok := a[key]; ok && v != nil {
		n := toI64(v, 0)
		return &n
	}
	return nil
}

func optInt(a map[string]any, key string) *int {
	if v, ok := a[key]; ok && v != nil {
		n := int(toI64(v, 0))
		return &n
	}
	return nil
}

func boolv(a map[string]any, key string, def bool) bool {
	if v, ok := a[key]; ok && v != nil {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}

func toI64(v any, def int64) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return def
		}
		return i
	case string:
		var out int64
		if _, err := fmt.Sscan(n, &out); err == nil {
			return out
		}
	}
	return def
}

// progressUpdates decodes the review payload.
func progressUpdates(raw any) []zdb.ProgressUpdate {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]zdb.ProgressUpdate, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var update zdb.ProgressUpdate
		for _, alias := range []string{"id", "node_id", "nodeId"} {
			if v, ok := obj[alias]; ok && v != nil {
				n := toI64(v, 0)
				update.ID = &n
				break
			}
		}
		for _, alias := range []string{"name", "node_name", "nodeName"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					update.Name = &s
					break
				}
			}
		}
		for _, alias := range []string{"forgetting_stage", "forgettingStage"} {
			if v, ok := obj[alias]; ok && v != nil {
				n := int(toI64(v, 0))
				update.ForgettingStage = &n
				break
			}
		}
		for _, alias := range []string{"last_reviewed_at", "lastReviewedAt"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					update.LastReviewedAt = &s
					break
				}
			}
		}
		if v, ok := obj["mastery"]; ok && v != nil {
			n := int(toI64(v, 0))
			update.Mastery = &n
		}
		if v, ok := obj["quality"]; ok && v != nil {
			if s, ok := v.(string); ok {
				update.Quality = &s
			}
		}
		if v, ok := obj["kind"]; ok && v != nil {
			if s, ok := v.(string); ok {
				update.Kind = &s
			}
		}
		if v, ok := obj["remembered"]; ok && v != nil {
			if b, ok := v.(bool); ok {
				update.Remembered = &b
			}
		}
		for _, alias := range []string{"days_ago", "daysAgo"} {
			if v, ok := obj[alias]; ok && v != nil {
				if f, ok := v.(float64); ok {
					update.DaysAgo = &f
					break
				}
			}
		}
		out = append(out, update)
	}
	return out
}

// splitParts decodes the split payload.
func splitParts(raw any) []zdb.SplitPart {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]zdb.SplitPart, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var part zdb.SplitPart
		part.Name = str(obj, "name")
		for _, alias := range []string{"description"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					part.Description = &s
				}
			}
		}
		for _, alias := range []string{"node_ids", "nodeIds"} {
			if v, ok := obj[alias]; ok && v != nil {
				if list, ok := v.([]any); ok {
					for _, entry := range list {
						part.NodeIDs = append(part.NodeIDs, toI64(entry, 0))
					}
				}
			}
		}
		out = append(out, part)
	}
	return out
}

// nodeInputs decodes a graph node list from the command args.
func nodeInputs(raw any) []zdb.NodeInput {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]zdb.NodeInput, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var node zdb.NodeInput
		node.Name = str(obj, "name")
		if v, ok := obj["key"]; ok && v != nil {
			if s, ok := v.(string); ok {
				node.Key = &s
			}
		}
		if v, ok := obj["summary"]; ok && v != nil {
			if s, ok := v.(string); ok {
				node.Summary = &s
			}
		}
		for _, alias := range []string{"parent_key", "parentKey"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					node.ParentKey = &s
				}
			}
		}
		if v, ok := obj["mastery"]; ok && v != nil {
			n := int(toI64(v, 0))
			node.Mastery = &n
		}
		out = append(out, node)
	}
	return out
}

// edgeInputs decodes a graph edge list from the command args.
func edgeInputs(raw any) []zdb.EdgeInput {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]zdb.EdgeInput, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var edge zdb.EdgeInput
		for _, alias := range []string{"from_key", "fromKey"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					edge.FromKey = s
				}
			}
		}
		for _, alias := range []string{"to_key", "toKey"} {
			if v, ok := obj[alias]; ok && v != nil {
				if s, ok := v.(string); ok {
					edge.ToKey = s
				}
			}
		}
		if v, ok := obj["relation"]; ok && v != nil {
			if s, ok := v.(string); ok {
				edge.Relation = &s
			}
		}
		out = append(out, edge)
	}
	return out
}

// nodePatches decodes a graph node patch list.
func nodePatches(raw any) []zdb.NodePatch {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]zdb.NodePatch, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		patch := zdb.NodePatch{ID: i64(obj, "id", 0)}
		if v, ok := obj["name"]; ok && v != nil {
			if s, ok := v.(string); ok {
				patch.Name = &s
			}
		}
		if v, ok := obj["summary"]; ok && v != nil {
			if s, ok := v.(string); ok {
				patch.Summary = &s
			}
		}
		if v, ok := obj["mastery"]; ok && v != nil {
			n := int(toI64(v, 0))
			patch.Mastery = &n
		}
		for _, alias := range []string{"parent_id", "parentId"} {
			if v, ok := obj[alias]; ok && v != nil {
				n := toI64(v, 0)
				patch.ParentID = &n
			}
		}
		for _, alias := range []string{"forgetting_stage", "forgettingStage"} {
			if v, ok := obj[alias]; ok && v != nil {
				n := int(toI64(v, 0))
				patch.ForgettingStage = &n
			}
		}
		for _, alias := range []string{"sort_order", "sortOrder"} {
			if v, ok := obj[alias]; ok && v != nil {
				n := int(toI64(v, 0))
				patch.SortOrder = &n
			}
		}
		out = append(out, patch)
	}
	return out
}

func i64slice(a map[string]any, key string) []int64 {
	raw, ok := a[key]
	if !ok || raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]int64, 0, len(list))
	for _, item := range list {
		out = append(out, toI64(item, 0))
	}
	return out
}
