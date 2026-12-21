package main

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// keptGroup is a set of copies that is there on purpose. It belongs to the content, so it
// survives renaming and moving. Only more copies than before bring the group back.
type keptGroup struct {
	Hash    string    `json:"hash"`
	Size    int64     `json:"size"`
	Paths   []string  `json:"paths"`
	Created time.Time `json:"created"`
}

// folderRule says that duplicates between two folders are fine. Both can be the same folder.
type folderRule struct {
	ID      int64     `json:"id"`
	First   string    `json:"first"`
	Second  string    `json:"second"`
	Created time.Time `json:"created"`
}

func (s *store) keptGroups() ([]keptGroup, error) {
	rows, err := s.Query("SELECT hash, size, paths, created FROM kept_groups ORDER BY created DESC, hash")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []keptGroup{}
	for rows.Next() {
		var kept keptGroup
		var paths string
		var created int64
		if err := rows.Scan(&kept.Hash, &kept.Size, &paths, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(paths), &kept.Paths); err != nil {
			return nil, err
		}
		kept.Created = time.Unix(created, 0)
		result = append(result, kept)
	}
	return result, rows.Err()
}

func (s *store) folderRules() ([]folderRule, error) {
	rows, err := s.Query("SELECT id, first, second, created FROM folder_rules ORDER BY first, second")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []folderRule{}
	for rows.Next() {
		var rule folderRule
		var created int64
		if err := rows.Scan(&rule.ID, &rule.First, &rule.Second, &created); err != nil {
			return nil, err
		}
		rule.Created = time.Unix(created, 0)
		result = append(result, rule)
	}
	return result, rows.Err()
}

func saveKeptGroup(tx *sql.Tx, hash string, size int64, paths []string) error {
	data, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO kept_groups (hash, size, paths, created) VALUES (?, ?, ?, ?)
		ON CONFLICT (hash) DO UPDATE SET paths = excluded.paths, created = excluded.created`,
		hash, size, string(data), time.Now().Unix())
	return err
}

// applyDecisions marks the groups that are there on purpose, and the new copies in groups that came back.
func applyDecisions(groups []group, kept []keptGroup, rules []folderRule) {
	keptByHash := map[string]keptGroup{}
	for _, decision := range kept {
		keptByHash[decision.Hash] = decision
	}
	for index := range groups {
		current := &groups[index]
		if decision, isKept := keptByHash[current.Hash]; isKept {
			if len(current.Files) <= len(decision.Paths) {
				current.IsKept = true
				continue
			}
			// The files are shared with the groups as read from the index.
			current.Files = slices.Clone(current.Files)
			for file := range current.Files {
				current.Files[file].IsNew = !slices.Contains(decision.Paths, current.Files[file].Path)
			}
		}
		current.IsKept = isCoveredByRules(current.Files, rules)
	}
}

// isCoveredByRules tells whether a rule allows every pair of files in a group.
func isCoveredByRules(files []groupFile, rules []folderRule) bool {
	if len(rules) == 0 {
		return false
	}
	type membership struct{ inFirst, inSecond bool }
	// Files that match the rules in the same way are the same case, which keeps large groups fast.
	cases := [][]membership{}
	counts := []int{}
	for _, file := range files {
		matches := make([]membership, len(rules))
		for index, rule := range rules {
			matches[index] = membership{isInside(file.Path, rule.First), isInside(file.Path, rule.Second)}
		}
		known := slices.IndexFunc(cases, func(other []membership) bool { return slices.Equal(other, matches) })
		if known < 0 {
			cases, counts = append(cases, matches), append(counts, 1)
		} else {
			counts[known]++
		}
	}
	isAllowed := func(a, b []membership) bool {
		for index := range rules {
			if a[index].inFirst && b[index].inSecond || a[index].inSecond && b[index].inFirst {
				return true
			}
		}
		return false
	}
	for a := range cases {
		for b := a; b < len(cases); b++ {
			if (a != b || counts[a] > 1) && !isAllowed(cases[a], cases[b]) {
				return false
			}
		}
	}
	return true
}

func (a *app) keepGroup(r *http.Request) (any, error) {
	groups, err := a.groups.all()
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(groups, func(group group) bool { return group.Hash == r.PathValue("hash") })
	if index < 0 {
		return nil, userError{http.StatusNotFound, "This group no longer exists."}
	}
	paths := []string{}
	for _, file := range groups[index].Files {
		paths = append(paths, file.Path)
	}
	defer a.groups.decisionsChanged()
	return nil, a.store.transaction(func(tx *sql.Tx) error {
		return saveKeptGroup(tx, groups[index].Hash, groups[index].Size, paths)
	})
}

func (a *app) forgetGroup(r *http.Request) (any, error) {
	defer a.groups.decisionsChanged()
	_, err := a.store.Exec("DELETE FROM kept_groups WHERE hash = ?", r.PathValue("hash"))
	return nil, err
}

// readRule reads the two folders of a rule, in a fixed order.
func readRule(r *http.Request) (first, second string, err error) {
	var input struct{ First, Second string }
	if err := readJSON(r, &input); err != nil {
		return "", "", err
	}
	first, second = filepath.Clean(input.First), filepath.Clean(input.Second)
	if !filepath.IsAbs(first) || !filepath.IsAbs(second) {
		return "", "", badRequest("Enter full paths, such as /volume1/photo.")
	}
	// A rule for a folder that isn't there would never apply, for example with a path as File Station shows it.
	for _, folder := range []string{first, second} {
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			return "", "", badRequest(fmt.Sprintf("There is no folder %s. Enter the full path, such as /volume1/photo.", folder))
		}
	}
	if cmp.Compare(first, second) > 0 {
		first, second = second, first
	}
	return first, second, nil
}

func (a *app) addRule(r *http.Request) (any, error) {
	first, second, err := readRule(r)
	if err != nil {
		return nil, err
	}
	defer a.groups.decisionsChanged()
	_, err = a.store.Exec("INSERT INTO folder_rules (first, second, created) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
		first, second, time.Now().Unix())
	return nil, err
}

// changeRule gives a rule other folders. If the same rule exists already, the two become one.
func (a *app) changeRule(r *http.Request) (any, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, badRequest("Unknown rule.")
	}
	first, second, err := readRule(r)
	if err != nil {
		return nil, err
	}
	defer a.groups.decisionsChanged()
	return nil, a.store.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM folder_rules WHERE first = ? AND second = ? AND id <> ?", first, second, id); err != nil {
			return err
		}
		result, err := tx.Exec("UPDATE folder_rules SET first = ?, second = ? WHERE id = ?", first, second, id)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count == 0 {
			return cmp.Or(err, error(userError{http.StatusNotFound, "This rule no longer exists."}))
		}
		return nil
	})
}

func (a *app) removeRule(r *http.Request) (any, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, badRequest("Unknown rule.")
	}
	defer a.groups.decisionsChanged()
	_, err = a.store.Exec("DELETE FROM folder_rules WHERE id = ?", id)
	return nil, err
}

func (a *app) listDecisions(*http.Request) (any, error) {
	kept, err := a.store.keptGroups()
	if err != nil {
		return nil, err
	}
	rules, err := a.store.folderRules()
	if err != nil {
		return nil, err
	}
	similar, err := a.store.keptSimilar()
	return map[string]any{"groups": kept, "rules": rules, "similar": similar}, err
}
