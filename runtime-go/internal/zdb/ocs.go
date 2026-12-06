package zdb

// FindByQuestion returns question-bank rows whose normalized title (and, when
// given, options) match the requested one. It backs the OCS /query endpoint:
// OCS sends the text it scraped from the page and expects the stored answer.
func (d *DB) FindByQuestion(title, options string) ([]Row, error) {
	normTitle := compactSpacing(normalizeSearchText(title))
	if normTitle == "" {
		return nil, nil
	}
	normOptions := compactSpacing(normalizeSearchText(options))

	// QuestionSearchText holds exactly these normalizations, so compare there
	// and join back to the full row.
	query := "SELECT " + questionColumns +
		" FROM QuestionSearchText st" +
		" INNER JOIN AIResponses ar ON ar.Id = st.Id" +
		" LEFT JOIN Folders f ON ar.FolderId = f.Id" +
		" WHERE st.Title = ?"
	args := []any{normTitle}
	if normOptions != "" {
		query += " AND st.Options = ?"
		args = append(args, normOptions)
	}
	query += " ORDER BY ar.Id DESC LIMIT 24"

	rows, err := d.sql.Query(query, args...)
	if err != nil {
		return nil, err
	}
	hits, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 || normOptions == "" {
		return hits, nil
	}

	// Options differ slightly (OCR noise, spacing): fall back to title only.
	rows, err = d.sql.Query("SELECT "+questionColumns+
		" FROM QuestionSearchText st"+
		" INNER JOIN AIResponses ar ON ar.Id = st.Id"+
		" LEFT JOIN Folders f ON ar.FolderId = f.Id"+
		" WHERE st.Title = ? ORDER BY ar.Id DESC LIMIT 24", normTitle)
	if err != nil {
		return nil, err
	}
	return scanRows(rows)
}