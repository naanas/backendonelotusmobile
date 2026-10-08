package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onelotuspt/api/internal/models"
)

type Repository struct {
	pool   *pgxpool.Pool
	schema string
}

func New(pool *pgxpool.Pool, schema string) *Repository {
	return &Repository{pool: pool, schema: schema}
}

func (r *Repository) tbl(name string) string {
	return fmt.Sprintf("%s.%s", r.schema, name)
}

func (r *Repository) GetSettings(ctx context.Context) (models.SiteSettings, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`SELECT key, value FROM %s`, r.tbl("site_settings")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := make(models.SiteSettings)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		settings[key] = value
	}
	return settings, rows.Err()
}

func (r *Repository) GetServices(ctx context.Context) ([]models.Service, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, slug, name, short_description, description, icon, sort_order
		FROM %s WHERE is_active = true ORDER BY sort_order
	`, r.tbl("services")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var services []models.Service
	for rows.Next() {
		var s models.Service
		if err := rows.Scan(&s.ID, &s.Slug, &s.Name, &s.ShortDescription, &s.Description, &s.Icon, &s.SortOrder); err != nil {
			return nil, err
		}
		services = append(services, s)
	}
	return ensureSlice(services), rows.Err()
}

func (r *Repository) GetServiceBySlug(ctx context.Context, slug string) (*models.Service, error) {
	var s models.Service
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT id::text, slug, name, short_description, description, icon, sort_order
		FROM %s WHERE slug = $1 AND is_active = true
	`, r.tbl("services")), slug).Scan(&s.ID, &s.Slug, &s.Name, &s.ShortDescription, &s.Description, &s.Icon, &s.SortOrder)
	if err != nil {
		return nil, err
	}

	packages, err := r.GetPackagesByServiceID(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	s.Packages = packages
	return &s, nil
}

func (r *Repository) GetPackagesByServiceID(ctx context.Context, serviceID string) ([]models.ServicePackage, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, service_id::text, name, duration, price, price_note, description, benefits, sort_order
		FROM %s WHERE service_id = $1 AND is_active = true ORDER BY sort_order
	`, r.tbl("service_packages")), serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var packages []models.ServicePackage
	for rows.Next() {
		var p models.ServicePackage
		if err := rows.Scan(&p.ID, &p.ServiceID, &p.Name, &p.Duration, &p.Price, &p.PriceNote, &p.Description, &p.Benefits, &p.SortOrder); err != nil {
			return nil, err
		}
		packages = append(packages, p)
	}
	return ensureSlice(packages), rows.Err()
}

func (r *Repository) GetPricelist(ctx context.Context) ([]models.PricelistGroup, error) {
	services, err := r.GetServices(ctx)
	if err != nil {
		return nil, err
	}

	var groups []models.PricelistGroup
	for _, s := range services {
		packages, err := r.GetPackagesByServiceID(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		groups = append(groups, models.PricelistGroup{Service: s, Packages: packages})
	}
	return groups, nil
}

func (r *Repository) GetTestimonials(ctx context.Context, featuredOnly bool) ([]models.Testimonial, error) {
	query := fmt.Sprintf(`
		SELECT id::text, name, content, rating, service_name, month_year, is_featured
		FROM %s WHERE is_active = true
	`, r.tbl("testimonials"))
	if featuredOnly {
		query += ` AND is_featured = true`
	}
	query += ` ORDER BY created_at DESC`

	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []models.Testimonial
	for rows.Next() {
		var t models.Testimonial
		if err := rows.Scan(&t.ID, &t.Name, &t.Content, &t.Rating, &t.ServiceName, &t.MonthYear, &t.IsFeatured); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) GetPosts(ctx context.Context) ([]models.PostSummary, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, slug, title, excerpt, cover_image, category, published_at
		FROM %s WHERE is_published = true ORDER BY published_at DESC
	`, r.tbl("posts")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var posts []models.PostSummary
	for rows.Next() {
		var p models.PostSummary
		if err := rows.Scan(&p.ID, &p.Slug, &p.Title, &p.Excerpt, &p.CoverImage, &p.Category, &p.PublishedAt); err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	return ensureSlice(posts), rows.Err()
}

func (r *Repository) GetPostBySlug(ctx context.Context, slug string) (*models.Post, error) {
	var p models.Post
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT id::text, slug, title, excerpt, content, cover_image, category, published_at
		FROM %s WHERE slug = $1 AND is_published = true
	`, r.tbl("posts")), slug).Scan(&p.ID, &p.Slug, &p.Title, &p.Excerpt, &p.Content, &p.CoverImage, &p.Category, &p.PublishedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) GetFAQs(ctx context.Context) ([]models.FAQ, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, question, answer, category
		FROM %s WHERE is_active = true ORDER BY sort_order
	`, r.tbl("faqs")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var faqs []models.FAQ
	for rows.Next() {
		var f models.FAQ
		if err := rows.Scan(&f.ID, &f.Question, &f.Answer, &f.Category); err != nil {
			return nil, err
		}
		faqs = append(faqs, f)
	}
	return ensureSlice(faqs), rows.Err()
}

func (r *Repository) CreateInquiry(ctx context.Context, req models.InquiryRequest) (string, error) {
	source := req.Source
	if source == "" {
		source = "website"
	}

	var id string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (name, phone, email, service_interest, message, preferred_date, source)
		VALUES ($1, $2, $3, $4, $5, $6::date, $7)
		RETURNING id::text
	`, r.tbl("inquiries")), req.Name, req.Phone, req.Email, req.ServiceInterest, req.Message, req.PreferredDate, source).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create inquiry: %w", err)
	}
	return id, nil
}

func (r *Repository) GetHomeData(ctx context.Context) (*models.HomeData, error) {
	settings, err := r.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	services, err := r.GetServices(ctx)
	if err != nil {
		return nil, err
	}
	testimonials, err := r.GetTestimonials(ctx, true)
	if err != nil {
		return nil, err
	}
	posts, err := r.GetPosts(ctx)
	if err != nil {
		return nil, err
	}
	if len(posts) > 3 {
		posts = posts[:3]
	}

	return &models.HomeData{
		Settings:     settings,
		Services:     services,
		Testimonials: testimonials,
		Posts:        posts,
	}, nil
}
