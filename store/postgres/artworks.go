package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const artworkColumns = `id, title, author, url, COALESCE(source_key, ''), images, favourites, created_at, updated_at`

var errNilArtwork = errors.New("artwork is nil")

type artworkStore struct {
	pool *pgxpool.Pool
}

func (a *artworkStore) Artwork(ctx context.Context, id int, url string) (*store.Artwork, error) {
	var (
		where string
		args  []any
	)

	switch {
	case id != 0 && url != "":
		where, args = `id = $1 AND url = $2`, []any{id, url}
	case id != 0:
		where, args = `id = $1`, []any{id}
	case url != "":
		where, args = `url = $1`, []any{url}
	default:
		return nil, store.ErrArtworkNotFound
	}

	query := `SELECT ` + artworkColumns + ` FROM artworks WHERE ` + where
	row := a.pool.QueryRow(ctx, query, args...)

	artwork := &store.Artwork{}
	if err := scanArtwork(row, artwork); err != nil {
		return nil, err
	}

	return artwork, nil
}

func (a *artworkStore) ArtworkByKey(ctx context.Context, key string) (*store.Artwork, error) {
	if key == "" {
		return nil, store.ErrArtworkNotFound
	}

	row := a.pool.QueryRow(ctx, `SELECT `+artworkColumns+` FROM artworks WHERE source_key = $1`, key)

	artwork := &store.Artwork{}
	if err := scanArtwork(row, artwork); err != nil {
		return nil, err
	}

	return artwork, nil
}

func (a *artworkStore) CreateArtwork(ctx context.Context, artwork *store.Artwork) (*store.Artwork, error) {
	if artwork == nil {
		return nil, errNilArtwork
	}

	now := time.Now().UTC()

	images := artwork.Images
	if images == nil {
		images = make([]string, 0)
	}

	row := a.pool.QueryRow(ctx, `INSERT INTO artworks (id, title, author, url, source_key, images, favourites, created_at, updated_at)
		VALUES (nextval('artwork_id_seq'), $1, $2, $3, NULLIF($4, ''), $5, 0, $6, $7)
		ON CONFLICT DO NOTHING
		RETURNING `+artworkColumns,
		artwork.Title, artwork.Author, artwork.URL, artwork.SourceKey, images, now, now,
	)

	created := &store.Artwork{}
	err := scanArtwork(row, created)
	if err == nil {
		return created, nil
	}

	if !errors.Is(err, store.ErrArtworkNotFound) {
		return nil, err
	}

	if artwork.SourceKey != "" {
		existing, err := a.ArtworkByKey(ctx, artwork.SourceKey)
		if err == nil {
			return existing, nil
		}

		if !errors.Is(err, store.ErrArtworkNotFound) {
			return nil, err
		}
	}

	existing, err := a.Artwork(ctx, 0, artwork.URL)
	if err != nil {
		return nil, err
	}

	if existing.SourceKey == "" && artwork.SourceKey != "" {
		tag, err := a.pool.Exec(ctx, `UPDATE artworks SET source_key = $1 WHERE id = $2 AND source_key IS NULL`,
			artwork.SourceKey, existing.ID,
		)
		if err != nil && !isUniqueViolation(err) {
			return nil, err
		}

		if err == nil && tag.RowsAffected() > 0 {
			existing.SourceKey = artwork.SourceKey
		}
	}

	return existing, nil
}

func (a *artworkStore) SearchArtworks(ctx context.Context, filter store.ArtworkFilter, opts ...store.ArtworkSearchOptions) ([]*store.Artwork, error) {
	opt := store.DefaultSearchOptions()
	if len(opts) != 0 {
		opt = opts[0]
	}

	where, args := artworkWhere(filter)

	order := "DESC"
	if opt.Order == store.Ascending {
		order = "ASC"
	}

	sortCol := "created_at"
	if opt.Sort == store.ByPopularity {
		sortCol = "favourites"
	}

	// id breaks ties so OFFSET pages never overlap or skip rows.
	query := fmt.Sprintf(`SELECT %s FROM artworks %s ORDER BY %s %s, id %s LIMIT $%d OFFSET $%d`,
		artworkColumns, where, sortCol, order, order, len(args)+1, len(args)+2,
	)
	args = append(args, opt.Limit, opt.Skip)

	rows, err := a.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	artworks := make([]*store.Artwork, 0)
	for rows.Next() {
		artwork := &store.Artwork{}
		if err := scanArtwork(rows, artwork); err != nil {
			return nil, err
		}

		artworks = append(artworks, artwork)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return artworks, nil
}

func artworkWhere(f store.ArtworkFilter) (string, []any) {
	clauses := make([]string, 0)
	args := make([]any, 0)

	if len(f.IDs) != 0 {
		args = append(args, f.IDs)
		clauses = append(clauses, fmt.Sprintf(`id = ANY($%d)`, len(args)))
	}

	if f.URL != "" {
		args = append(args, f.URL)
		clauses = append(clauses, fmt.Sprintf(`url = $%d`, len(args)))
	}

	if f.Query != "" {
		args = append(args, "%"+escapeILIKE(f.Query)+"%")
		clauses = append(clauses, fmt.Sprintf(`(author ILIKE $%d ESCAPE '\' OR title ILIKE $%d ESCAPE '\')`, len(args), len(args)))
	}

	if f.Author != "" {
		args = append(args, "%"+escapeILIKE(f.Author)+"%")
		clauses = append(clauses, fmt.Sprintf(`author ILIKE $%d ESCAPE '\'`, len(args)))
	}

	if f.Title != "" {
		args = append(args, "%"+escapeILIKE(f.Title)+"%")
		clauses = append(clauses, fmt.Sprintf(`title ILIKE $%d ESCAPE '\'`, len(args)))
	}

	if f.Time != 0 {
		args = append(args, time.Now().Add(-f.Time))
		clauses = append(clauses, fmt.Sprintf(`created_at >= $%d`, len(args)))
	}

	if len(clauses) == 0 {
		return "", nil
	}

	return "WHERE " + strings.Join(clauses, " AND "), args
}

type artworkRow interface {
	Scan(dest ...any) error
}

func scanArtwork(row artworkRow, a *store.Artwork) error {
	if err := row.Scan(&a.ID, &a.Title, &a.Author, &a.URL, &a.SourceKey, &a.Images, &a.Favorites, &a.CreatedAt, &a.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrArtworkNotFound
		}

		return fmt.Errorf("failed to scan artwork: %w", err)
	}

	if a.Images == nil {
		a.Images = make([]string, 0)
	}

	return nil
}
