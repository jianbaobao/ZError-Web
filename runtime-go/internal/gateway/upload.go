package gateway

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxUploadSize = 200 << 20 // 200 MiB per file
	maxFormMemory = 32 << 20
)

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayRequest(r) && !s.authed(r) {
		s.renderLogin(w, "登录已过期，请重新输入访问密码。")
		return
	}
	if r.Method == http.MethodGet {
		s.renderUpload(w, r, "")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxFormMemory); err != nil {
		s.renderUpload(w, r, "上传失败："+err.Error())
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		s.renderUpload(w, r, "没有选择文件。")
		return
	}

	var saved []string
	for _, header := range files {
		name := sanitizeName(header.Filename)
		if name == "" {
			continue
		}
		src, err := header.Open()
		if err != nil {
			s.renderUpload(w, r, "读取文件失败："+err.Error())
			return
		}
		dstPath := filepath.Join(s.uploadPath, s.uniqueName(name))
		dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
		if err != nil {
			src.Close()
			s.renderUpload(w, r, "写入文件失败："+err.Error())
			return
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		dst.Close()
		if copyErr != nil {
			_ = os.Remove(dstPath)
			s.renderUpload(w, r, "写入文件失败："+copyErr.Error())
			return
		}
		saved = append(saved, filepath.Base(dstPath))
	}
	if len(saved) == 0 {
		s.renderUpload(w, r, "没有可保存的文件。")
		return
	}
	s.log.Printf("uploaded %d file(s): %s", len(saved), strings.Join(saved, ", "))
	http.Redirect(w, r, s.cfg.BaseURL()+"upload?ok=1", http.StatusSeeOther)
}

func (s *Server) handleUploadDelete(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayRequest(r) && !s.authed(r) {
		s.renderLogin(w, "登录已过期，请重新输入访问密码。")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := filepath.Base(r.PostFormValue("name"))
	if name != "" && name != "." && name != ".." {
		target := filepath.Join(s.uploadPath, name)
		if strings.HasPrefix(target, s.uploadPath+string(os.PathSeparator)) {
			_ = os.Remove(target)
			s.log.Printf("deleted upload %s", name)
		}
	}
	http.Redirect(w, r, s.cfg.BaseURL()+"upload", http.StatusSeeOther)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayRequest(r) && !s.authed(r) {
		s.renderLogin(w, "登录已过期，请重新输入访问密码。")
		return
	}
	name := filepath.Base(strings.TrimPrefix(r.URL.Path, "/uploads/"))
	if name == "" || name == "." || name == ".." {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.uploadPath, name)
	if info, err := os.Stat(full); err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeFile(w, r, full)
}

type uploadRow struct {
	Name string
	Size string
	When string
}

func (s *Server) renderUpload(w http.ResponseWriter, r *http.Request, message string) {
	entries, _ := os.ReadDir(s.uploadPath)
	var rows []uploadRow
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		rows = append(rows, uploadRow{
			Name: entry.Name(),
			Size: humanSize(info.Size()),
			When: info.ModTime().Format("2006-01-02 15:04"),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].When > rows[j].When })

	if message == "" && r.URL.Query().Get("ok") != "" {
		message = "上传成功。"
	}
	var msgHTML string
	if message != "" {
		msgHTML = `<div class="msg">` + html.EscapeString(message) + `</div>`
	}
	var body strings.Builder
	if len(rows) == 0 {
		body.WriteString(`<tr><td colspan="4" class="empty">还没有上传文件。</td></tr>`)
	}
	base := s.cfg.BaseURL()
	for _, row := range rows {
		body.WriteString(fmt.Sprintf(
			`<tr><td class="name">%s</td><td>%s</td><td>%s</td><td class="ops">`+
				`<a class="btn ghost" href="%suploads/%s">下载</a>`+
				`<form method="post" action="%supload/delete" style="display:inline">`+
				`<input type="hidden" name="name" value="%s">`+
				`<button class="btn ghost" type="submit">删除</button></form></td></tr>`,
			html.EscapeString(row.Name), row.Size, row.When,
			base, url.PathEscape(row.Name), base, html.EscapeString(row.Name),
		))
	}

	page := strings.NewReplacer(
		"__BASE__", base,
		"__MESSAGE__", msgHTML,
		"__UPLOAD_DIR__", html.EscapeString(s.uploadPath),
		"__LIST__", body.String(),
	).Replace(uploadPageTemplate)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

func sanitizeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" {
		return "upload.bin"
	}
	if len(name) > 120 {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		if len(base) > 100 {
			base = base[:100]
		}
		name = base + ext
	}
	return name
}

// uniqueName returns name, or "base (1).ext" style if it already exists.
func (s *Server) uniqueName(name string) string {
	if _, err := os.Stat(filepath.Join(s.uploadPath, name)); errors.Is(err, os.ErrNotExist) {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(filepath.Join(s.uploadPath, candidate)); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano(), ext)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
