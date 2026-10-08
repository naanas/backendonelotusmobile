package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/onelotuspt/api/internal/models"
)

func (r *Repository) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s`, r.tbl("admin_users"))).Scan(&n)
	return n, err
}

func (r *Repository) CreateAdmin(ctx context.Context, email, name, passwordHash string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		INSERT INTO %s (email, name, password_hash) VALUES ($1, $2, $3)
	`, r.tbl("admin_users")), email, name, passwordHash)
	return err
}

func (r *Repository) GetAdminByEmail(ctx context.Context, email string) (*models.AdminUser, string, error) {
	var a models.AdminUser
	var hash string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT id::text, email, name, password_hash, is_active, created_at
		FROM %s WHERE email = $1 AND is_active = true
	`, r.tbl("admin_users")), email).Scan(&a.ID, &a.Email, &a.Name, &hash, &a.IsActive, &a.CreatedAt)
	if err != nil {
		return nil, "", err
	}
	return &a, hash, nil
}

func (r *Repository) GetDashboardStats(ctx context.Context) (*models.DashboardStats, error) {
	var s models.DashboardStats
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT
			(SELECT COUNT(*) FROM %s WHERE is_active = true),
			(SELECT COUNT(*) FROM %s WHERE is_active = true),
			(SELECT COUNT(*) FROM %s WHERE is_active = true),
			(SELECT COUNT(*) FROM %s WHERE is_published = true),
			(SELECT COUNT(*) FROM %s WHERE is_active = true),
			(SELECT COUNT(*) FROM %s),
			(SELECT COUNT(*) FROM %s WHERE status = 'new')
	`, r.tbl("services"), r.tbl("service_packages"), r.tbl("testimonials"),
		r.tbl("posts"), r.tbl("faqs"), r.tbl("inquiries"), r.tbl("inquiries"))).Scan(
		&s.Services, &s.Packages, &s.Testimonials, &s.Posts, &s.FAQs, &s.Inquiries, &s.NewInquiries)
	return &s, err
}

func (r *Repository) GetAllInquiries(ctx context.Context) ([]models.Inquiry, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, name, phone, email, service_interest, message, preferred_date, source, status, created_at
		FROM %s ORDER BY created_at DESC
	`, r.tbl("inquiries")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []models.Inquiry
	for rows.Next() {
		var i models.Inquiry
		if err := rows.Scan(&i.ID, &i.Name, &i.Phone, &i.Email, &i.ServiceInterest, &i.Message, &i.PreferredDate, &i.Source, &i.Status, &i.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) UpdateInquiryStatus(ctx context.Context, id, status string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`UPDATE %s SET status = $2 WHERE id = $1`, r.tbl("inquiries")), id, status)
	return err
}

func (r *Repository) GetAllServicesAdmin(ctx context.Context) ([]models.Service, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, slug, name, short_description, description, icon, sort_order
		FROM %s ORDER BY sort_order
	`, r.tbl("services")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []models.Service
	for rows.Next() {
		var s models.Service
		if err := rows.Scan(&s.ID, &s.Slug, &s.Name, &s.ShortDescription, &s.Description, &s.Icon, &s.SortOrder); err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) CreateService(ctx context.Context, s models.UpsertService) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (slug, name, short_description, description, icon, sort_order, is_active)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id::text
	`, r.tbl("services")), s.Slug, s.Name, s.ShortDescription, s.Description, s.Icon, s.SortOrder, s.IsActive).Scan(&id)
	return id, err
}

func (r *Repository) UpdateService(ctx context.Context, id string, s models.UpsertService) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET slug=$2, name=$3, short_description=$4, description=$5, icon=$6, sort_order=$7, is_active=$8, updated_at=NOW()
		WHERE id=$1
	`, r.tbl("services")), id, s.Slug, s.Name, s.ShortDescription, s.Description, s.Icon, s.SortOrder, s.IsActive)
	return err
}

func (r *Repository) DeleteService(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id=$1`, r.tbl("services")), id)
	return err
}

func (r *Repository) GetAllPackagesAdmin(ctx context.Context) ([]models.ServicePackage, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, service_id::text, name, duration, price, price_note, description, benefits, sort_order
		FROM %s ORDER BY service_id, sort_order
	`, r.tbl("service_packages")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []models.ServicePackage
	for rows.Next() {
		var p models.ServicePackage
		if err := rows.Scan(&p.ID, &p.ServiceID, &p.Name, &p.Duration, &p.Price, &p.PriceNote, &p.Description, &p.Benefits, &p.SortOrder); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) CreatePackage(ctx context.Context, p models.UpsertPackage) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (service_id, name, duration, price, price_note, description, benefits, sort_order, is_active)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id::text
	`, r.tbl("service_packages")), p.ServiceID, p.Name, p.Duration, p.Price, p.PriceNote, p.Description, p.Benefits, p.SortOrder, p.IsActive).Scan(&id)
	return id, err
}

func (r *Repository) UpdatePackage(ctx context.Context, id string, p models.UpsertPackage) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET service_id=$2, name=$3, duration=$4, price=$5, price_note=$6, description=$7, benefits=$8, sort_order=$9, is_active=$10
		WHERE id=$1
	`, r.tbl("service_packages")), id, p.ServiceID, p.Name, p.Duration, p.Price, p.PriceNote, p.Description, p.Benefits, p.SortOrder, p.IsActive)
	return err
}

func (r *Repository) DeletePackage(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id=$1`, r.tbl("service_packages")), id)
	return err
}

func (r *Repository) GetAllTestimonialsAdmin(ctx context.Context) ([]models.Testimonial, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, name, content, rating, service_name, month_year, is_featured, is_active
		FROM %s ORDER BY created_at DESC
	`, r.tbl("testimonials")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []models.Testimonial
	for rows.Next() {
		var t models.Testimonial
		var isActive bool
		if err := rows.Scan(&t.ID, &t.Name, &t.Content, &t.Rating, &t.ServiceName, &t.MonthYear, &t.IsFeatured, &isActive); err != nil {
			return nil, err
		}
		_ = isActive
		items = append(items, t)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) CreateTestimonial(ctx context.Context, t models.UpsertTestimonial) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (name, content, rating, service_name, month_year, is_featured, is_active)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id::text
	`, r.tbl("testimonials")), t.Name, t.Content, t.Rating, t.ServiceName, t.MonthYear, t.IsFeatured, t.IsActive).Scan(&id)
	return id, err
}

func (r *Repository) UpdateTestimonial(ctx context.Context, id string, t models.UpsertTestimonial) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET name=$2, content=$3, rating=$4, service_name=$5, month_year=$6, is_featured=$7, is_active=$8 WHERE id=$1
	`, r.tbl("testimonials")), id, t.Name, t.Content, t.Rating, t.ServiceName, t.MonthYear, t.IsFeatured, t.IsActive)
	return err
}

func (r *Repository) DeleteTestimonial(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id=$1`, r.tbl("testimonials")), id)
	return err
}

func (r *Repository) GetAllPostsAdmin(ctx context.Context) ([]models.Post, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, slug, title, excerpt, content, cover_image, category, published_at
		FROM %s ORDER BY created_at DESC
	`, r.tbl("posts")))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []models.Post
	for rows.Next() {
		var p models.Post
		if err := rows.Scan(&p.ID, &p.Slug, &p.Title, &p.Excerpt, &p.Content, &p.CoverImage, &p.Category, &p.PublishedAt); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return ensureSlice(items), rows.Err()
}

func (r *Repository) CreatePost(ctx context.Context, p models.UpsertPost) (string, error) {
	var id string
	var publishedAt *time.Time
	if p.IsPublished {
		now := time.Now()
		publishedAt = &now
	}
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (slug, title, excerpt, content, cover_image, category, is_published, published_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id::text
	`, r.tbl("posts")), p.Slug, p.Title, p.Excerpt, p.Content, p.CoverImage, p.Category, p.IsPublished, publishedAt).Scan(&id)
	return id, err
}

func (r *Repository) UpdatePost(ctx context.Context, id string, p models.UpsertPost) error {
	var publishedAt *time.Time
	if p.IsPublished {
		now := time.Now()
		publishedAt = &now
	}
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET slug=$2, title=$3, excerpt=$4, content=$5, cover_image=$6, category=$7, is_published=$8, published_at=COALESCE(published_at,$9), updated_at=NOW()
		WHERE id=$1
	`, r.tbl("posts")), id, p.Slug, p.Title, p.Excerpt, p.Content, p.CoverImage, p.Category, p.IsPublished, publishedAt)
	return err
}

func (r *Repository) DeletePost(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id=$1`, r.tbl("posts")), id)
	return err
}

func (r *Repository) GetAllFAQsAdmin(ctx context.Context) ([]models.FAQ, error) {
	return r.GetFAQs(ctx)
}

func (r *Repository) CreateFAQ(ctx context.Context, f models.UpsertFAQ) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (question, answer, category, sort_order, is_active) VALUES ($1,$2,$3,$4,$5) RETURNING id::text
	`, r.tbl("faqs")), f.Question, f.Answer, f.Category, f.SortOrder, f.IsActive).Scan(&id)
	return id, err
}

func (r *Repository) UpdateFAQ(ctx context.Context, id string, f models.UpsertFAQ) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET question=$2, answer=$3, category=$4, sort_order=$5, is_active=$6 WHERE id=$1
	`, r.tbl("faqs")), id, f.Question, f.Answer, f.Category, f.SortOrder, f.IsActive)
	return err
}

func (r *Repository) DeleteFAQ(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id=$1`, r.tbl("faqs")), id)
	return err
}

func (r *Repository) UpdateSettings(ctx context.Context, settings map[string]string) error {
	for k, v := range settings {
		_, err := r.pool.Exec(ctx, fmt.Sprintf(`
			INSERT INTO %s (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, r.tbl("site_settings")), k, v)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) Warmup(ctx context.Context) error {
	if err := r.pool.Ping(ctx); err != nil {
		return err
	}
	_, err := r.pool.Exec(ctx, fmt.Sprintf(`SELECT 1 FROM %s LIMIT 1`, r.tbl("services")))
	return err
}
