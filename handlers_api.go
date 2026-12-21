package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ISBN lookup without Google: Open Library (Internet Archive), keyless.
//
// Pipeline, cheapest first:
//  1. Our own DB — if the ISBN (in either 10- or 13-digit form) is already
//     catalogued, say so immediately instead of filling the form.
//  2. In-memory cache of previous lookups (hits 24h, misses 1h).
//  3. One Open Library request asking for BOTH forms of the ISBN at once
//     (bibkeys=ISBN:13,ISBN:10): some editions are indexed under only one.
//  4. Author names and publisher are resolved against existing records, so
//     known authors keep their exact first/last split (Spanish compound
//     surnames can't be split reliably by heuristics).

type isbnAuthor struct {
	First string `json:"first"`
	Last  string `json:"last"`
	Known bool   `json:"known"`
}

type isbnResult struct {
	Found          bool         `json:"found"`
	Exists         bool         `json:"exists,omitempty"`
	BookID         int          `json:"bookId,omitempty"`
	Title          string       `json:"title,omitempty"`
	Authors        []isbnAuthor `json:"authors,omitempty"`
	Publisher      string       `json:"publisher,omitempty"`
	PublisherKnown bool         `json:"publisherKnown,omitempty"`
	Subjects       []string     `json:"subjects,omitempty"`
	Source         string       `json:"source,omitempty"`
}

// olBook is the external record before resolution against our DB (cached).
type olBook struct {
	Title     string
	Authors   []string
	Publisher string
	Subjects  []string
}

type isbnCacheEntry struct {
	book    *olBook // nil = not found
	expires time.Time
}

type isbnCache struct {
	mu sync.Mutex
	m  map[string]isbnCacheEntry
}

func (c *isbnCache) get(isbn string) (*olBook, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[isbn]
	if !ok || time.Now().After(e.expires) {
		return nil, false
	}
	return e.book, true
}

func (c *isbnCache) put(isbn string, b *olBook) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[string]isbnCacheEntry)
	}
	if len(c.m) > 2000 { // tope simple: vaciar es más barato que un LRU
		c.m = make(map[string]isbnCacheEntry)
	}
	ttl := 24 * time.Hour
	if b == nil {
		ttl = time.Hour
	}
	c.m[isbn] = isbnCacheEntry{book: b, expires: time.Now().Add(ttl)}
}

var lookupClient = &http.Client{Timeout: 8 * time.Second}

// isbnVariants returns the ISBN plus its 10↔13 counterpart when one exists.
func isbnVariants(isbn string) []string {
	out := []string{isbn}
	switch len(isbn) {
	case 13:
		if strings.HasPrefix(isbn, "978") {
			core := isbn[3:12]
			sum := 0
			for i, r := range core {
				sum += (10 - i) * int(r-'0')
			}
			c := (11 - sum%11) % 11
			check := "X"
			if c < 10 {
				check = string(rune('0' + c))
			}
			out = append(out, core+check)
		}
	case 10:
		core := "978" + isbn[:9]
		sum := 0
		for i, r := range core {
			w := 1
			if i%2 == 1 {
				w = 3
			}
			sum += w * int(r-'0')
		}
		out = append(out, core+string(rune('0'+(10-sum%10)%10)))
	}
	return out
}

func fetchOpenLibrary(ctx context.Context, variants []string) (*olBook, error) {
	keys := make([]string, len(variants))
	for i, v := range variants {
		keys[i] = "ISBN:" + v
	}
	u := "https://openlibrary.org/api/books?format=json&jscmd=data&bibkeys=" + url.QueryEscape(strings.Join(keys, ","))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Qumran/1.0 (biblioteca personal)")
	resp, err := lookupClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("open library: HTTP %d", resp.StatusCode)
	}

	type named struct {
		Name string `json:"name"`
	}
	var data map[string]struct {
		Title      string  `json:"title"`
		Authors    []named `json:"authors"`
		Publishers []named `json:"publishers"`
		Subjects   []named `json:"subjects"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	for _, k := range keys { // preferir el orden: primero la forma tecleada
		d, ok := data[k]
		if !ok || d.Title == "" {
			continue
		}
		b := &olBook{Title: d.Title}
		for _, a := range d.Authors {
			if n := strings.TrimSpace(a.Name); n != "" {
				b.Authors = append(b.Authors, n)
			}
		}
		if len(d.Publishers) > 0 {
			b.Publisher = strings.TrimSpace(d.Publishers[0].Name)
		}
		for _, s := range d.Subjects {
			b.Subjects = append(b.Subjects, s.Name)
		}
		return b, nil
	}
	return nil, nil
}

// splitName is the fallback for authors we don't know yet: the last word
// is the last name ("Friedrich Nietzsche" → Nietzsche, Friedrich).
func splitName(full string) (first, last string) {
	parts := strings.Fields(full)
	if len(parts) <= 1 {
		return "", full
	}
	return strings.Join(parts[:len(parts)-1], " "), parts[len(parts)-1]
}

func (app *application) isbnLookupHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	ctx := r.Context()

	isbn := onlyDigits(r.URL.Query().Get("isbn"))
	if len(isbn) != 10 && len(isbn) != 13 {
		writeJSON(isbnResult{Found: false})
		return
	}
	variants := isbnVariants(isbn)

	// 1. ¿Ya está en la biblioteca?
	var id int
	var title string
	err := app.db.pool.QueryRow(ctx,
		`SELECT id, title FROM books WHERE isbn = ANY($1) LIMIT 1`, variants).Scan(&id, &title)
	if err == nil {
		writeJSON(isbnResult{Found: true, Exists: true, BookID: id, Title: title})
		return
	}

	// 2. Caché  3. Open Library
	book, cached := app.isbnCache.get(isbn)
	if !cached {
		book, err = fetchOpenLibrary(ctx, variants)
		if err != nil {
			slog.Error("error consultando Open Library", "isbn", isbn, "err", err)
			writeJSON(isbnResult{Found: false}) // sin cachear: puede ser un fallo temporal
			return
		}
		app.isbnCache.put(isbn, book)
	}
	if book == nil {
		writeJSON(isbnResult{Found: false})
		return
	}

	// 4. Resolver autores y editorial contra la BD
	res := isbnResult{Found: true, Title: book.Title, Subjects: book.Subjects, Source: "Open Library"}
	for _, name := range book.Authors {
		a := isbnAuthor{}
		err := app.db.pool.QueryRow(ctx, `
			SELECT COALESCE(first_name, ''), last_name FROM authors
			WHERE LOWER(TRIM(COALESCE(first_name, '') || ' ' || last_name)) = LOWER($1)
			   OR LOWER(last_name) = LOWER($1)
			ORDER BY (first_name IS NOT NULL) DESC
			LIMIT 1`, name).Scan(&a.First, &a.Last)
		if err == nil {
			a.Known = true
		} else {
			a.First, a.Last = splitName(name)
		}
		res.Authors = append(res.Authors, a)
	}
	if book.Publisher != "" {
		res.Publisher = book.Publisher
		var known string
		if err := app.db.pool.QueryRow(ctx,
			`SELECT name FROM publishers WHERE LOWER(name) = LOWER($1) LIMIT 1`,
			book.Publisher).Scan(&known); err == nil {
			res.Publisher, res.PublisherKnown = known, true
		}
	}
	writeJSON(res)
}
