package zdb

// bootstrap creates the tables and triggers ZError itself would create on first
// launch. The DDL is copied from ZError's Rust sources (database/schema.rs and
// database/question_search.rs) so a pure-web deployment has a usable question
// bank without ever starting the desktop app. ZError's own startup is
// idempotent (CREATE ... IF NOT EXISTS plus ensure_column), so it can adopt the
// file later without conflicts.
const schemaSQL = `
CREATE TABLE IF NOT EXISTS Folders (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  Name TEXT NOT NULL,
  ParentId INTEGER DEFAULT 0,
  CreateTime DATETIME DEFAULT CURRENT_TIMESTAMP
);
INSERT OR IGNORE INTO Folders (Id, Name, ParentId) VALUES (0, '默认文件夹', 0);

CREATE TABLE IF NOT EXISTS AIResponses (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  Question TEXT NOT NULL,
  Options TEXT,
  QuestionType TEXT,
  Answer TEXT NOT NULL,
  CreateTime DATETIME DEFAULT CURRENT_TIMESTAMP,
  FolderId INTEGER DEFAULT 0,
  FolderName TEXT DEFAULT '默认文件夹',
  IsAi BOOLEAN DEFAULT 1,
  IsPendingCorrection BOOLEAN DEFAULT 0,
  Importance INTEGER DEFAULT 0,
  Mastery INTEGER DEFAULT 0,
  Difficulty INTEGER DEFAULT 0
);

CREATE TABLE IF NOT EXISTS QuestionKnowledgeNodes (
  QuestionId INTEGER NOT NULL,
  NodeId INTEGER NOT NULL,
  PRIMARY KEY (QuestionId, NodeId)
);

CREATE TABLE IF NOT EXISTS QuestionPracticeHistory (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  QuestionId INTEGER NOT NULL,
  UserAnswer TEXT NOT NULL DEFAULT '',
  IsCorrect INTEGER DEFAULT 0,
  Note TEXT DEFAULT '',
  Source TEXT DEFAULT 'agent',
  CreateTime DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS StudySubjects (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  Name TEXT NOT NULL,
  Description TEXT DEFAULT '',
  CreateTime DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS StudyGraphNodes (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  SubjectId INTEGER NOT NULL,
  NodeKey TEXT NOT NULL,
  Name TEXT NOT NULL,
  Summary TEXT DEFAULT '',
  Mastery INTEGER DEFAULT 0,
  ParentId INTEGER,
  SortOrder INTEGER DEFAULT 0,
  ForgettingStage INTEGER DEFAULT 0,
  LastReviewedAt TEXT
);

CREATE TABLE IF NOT EXISTS StudyGraphEdges (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  SubjectId INTEGER NOT NULL,
  FromId INTEGER NOT NULL,
  ToId INTEGER NOT NULL,
  Relation TEXT DEFAULT ''
);

CREATE TABLE IF NOT EXISTS StudyActivity (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  SubjectId INTEGER NOT NULL,
  Kind TEXT NOT NULL,
  Names TEXT DEFAULT '[]',
  QuestionCount INTEGER DEFAULT 0,
  CorrectCount INTEGER DEFAULT 0,
  CreateTime TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS StudyTimelineSummary (
  Id INTEGER PRIMARY KEY AUTOINCREMENT,
  SubjectId INTEGER NOT NULL,
  Text TEXT NOT NULL,
  StartTime TEXT NOT NULL,
  EndTime TEXT NOT NULL,
  CoveredThroughId INTEGER NOT NULL,
  ActivityCount INTEGER DEFAULT 0,
  CreateTime TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS RequestLogs (
  LogId INTEGER PRIMARY KEY AUTOINCREMENT,
  RequestId TEXT NOT NULL,
  Timestamp TEXT NOT NULL,
  Method TEXT NOT NULL,
  Path TEXT NOT NULL,
  Status INTEGER,
  ResponseTime INTEGER,
  RequestBody TEXT,
  ResponseBody TEXT,
  Headers TEXT,
  Ip TEXT,
  UserAgent TEXT,
  Stage TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_request_logs_request_id ON RequestLogs(RequestId);

CREATE TABLE IF NOT EXISTS DailyRequestCounts (
  Day TEXT PRIMARY KEY,
  Count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS QuestionSearchText (
  Id INTEGER PRIMARY KEY,
  MatchTitle TEXT NOT NULL,
  Title TEXT NOT NULL,
  Options TEXT NOT NULL,
  Answer TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_question_match_title ON QuestionSearchText(MatchTitle);
CREATE VIRTUAL TABLE IF NOT EXISTS QuestionSearchGrams USING fts5(Grams);

CREATE TRIGGER IF NOT EXISTS question_search_insert AFTER INSERT ON AIResponses BEGIN
  INSERT INTO QuestionSearchText VALUES (
    new.Id, ze_match_title(new.Question), ze_search_text(new.Question),
    ze_search_text(COALESCE(new.Options, '')), ze_search_text(new.Answer)
  );
  INSERT INTO QuestionSearchGrams(rowid, Grams)
    SELECT Id, ze_title_grams(MatchTitle) FROM QuestionSearchText WHERE Id = new.Id;
END;

CREATE TRIGGER IF NOT EXISTS question_search_delete AFTER DELETE ON AIResponses BEGIN
  DELETE FROM QuestionSearchText WHERE Id = old.Id;
  DELETE FROM QuestionSearchGrams WHERE rowid = old.Id;
END;

CREATE TRIGGER IF NOT EXISTS question_search_update AFTER UPDATE OF Question, Options, Answer ON AIResponses
WHEN old.Question IS NOT new.Question OR old.Options IS NOT new.Options OR old.Answer IS NOT new.Answer
BEGIN
  UPDATE QuestionSearchText SET MatchTitle = ze_match_title(new.Question),
    Title = ze_search_text(new.Question), Options = ze_search_text(COALESCE(new.Options, '')),
    Answer = ze_search_text(new.Answer) WHERE Id = new.Id;
  DELETE FROM QuestionSearchGrams WHERE rowid = new.Id;
  INSERT INTO QuestionSearchGrams(rowid, Grams)
    SELECT Id, ze_title_grams(MatchTitle) FROM QuestionSearchText WHERE Id = new.Id;
END;
`

// bootstrap applies the schema in one transaction.
func (d *DB) bootstrap() error {
	if _, err := d.sql.Exec(schemaSQL); err != nil {
		return err
	}
	return nil
}
