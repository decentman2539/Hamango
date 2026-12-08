package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type Source struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Path string `json:"-"`
}

func (lib *Library) Sources() ([]Source, error) {
	sources := []Source{{ID: 1, Name: "我的书库", Path: lib.root}}
	rows, err := lib.db.Query("SELECT id,name,path FROM library_roots ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Source
		if err := rows.Scan(&s.ID, &s.Name, &s.Path); err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, rows.Err()
}

func (lib *Library) AddLibrary(name, path string) (Source, error) {
	var source Source
	name = strings.TrimSpace(name)
	if name == "" || !filepath.IsAbs(path) {
		return source, errors.New("请填写书库名称及绝对目录")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return source, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return source, err
	}
	if !info.IsDir() {
		return source, errors.New("请选择目录")
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	sources, err := lib.Sources()
	if err != nil {
		return source, err
	}
	for _, existing := range sources {
		root, err := filepath.Abs(existing.Path)
		if err != nil {
			return source, err
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		if existing.Name == name || root == path || strings.HasPrefix(path, root+string(filepath.Separator)) || strings.HasPrefix(root, path+string(filepath.Separator)) {
			return source, errors.New("书库名称重复或目录重叠")
		}
	}
	err = lib.db.QueryRow("INSERT INTO library_roots(id,name,path) SELECT COALESCE(MAX(id),1)+1,?,? FROM library_roots RETURNING id", name, path).Scan(&source.ID)
	if err != nil {
		return source, err
	}
	source.Name, source.Path = name, path
	_, err = lib.refresh()
	return source, err
}
