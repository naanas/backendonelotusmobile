package models

import "time"

type AdminUser struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
}

type LoginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

type DashboardStats struct {
	Services     int `json:"services"`
	Packages     int `json:"packages"`
	Testimonials int `json:"testimonials"`
	Posts        int `json:"posts"`
	FAQs         int `json:"faqs"`
	Inquiries    int `json:"inquiries"`
	NewInquiries int `json:"new_inquiries"`
}

type Inquiry struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Phone           string     `json:"phone"`
	Email           *string    `json:"email"`
	ServiceInterest *string    `json:"service_interest"`
	Message         *string    `json:"message"`
	PreferredDate   *time.Time `json:"preferred_date"`
	Source          string     `json:"source"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
}

type UpdateInquiryStatus struct {
	Status string `json:"status" binding:"required"`
}

type UpsertService struct {
	Slug             string  `json:"slug" binding:"required"`
	Name             string  `json:"name" binding:"required"`
	ShortDescription *string `json:"short_description"`
	Description      *string `json:"description"`
	Icon             *string `json:"icon"`
	SortOrder        int     `json:"sort_order"`
	IsActive         bool    `json:"is_active"`
}

type UpsertPackage struct {
	ServiceID   string  `json:"service_id" binding:"required"`
	Name        string  `json:"name" binding:"required"`
	Duration    *string `json:"duration"`
	Price       int64   `json:"price" binding:"required"`
	PriceNote   *string `json:"price_note"`
	Description *string `json:"description"`
	Benefits    *string `json:"benefits"`
	SortOrder   int     `json:"sort_order"`
	IsActive    bool    `json:"is_active"`
}

type UpsertTestimonial struct {
	Name        string  `json:"name" binding:"required"`
	Content     string  `json:"content" binding:"required"`
	Rating      int     `json:"rating"`
	ServiceName *string `json:"service_name"`
	MonthYear   *string `json:"month_year"`
	IsFeatured  bool    `json:"is_featured"`
	IsActive    bool    `json:"is_active"`
}

type UpsertPost struct {
	Slug        string  `json:"slug" binding:"required"`
	Title       string  `json:"title" binding:"required"`
	Excerpt     *string `json:"excerpt"`
	Content     string  `json:"content" binding:"required"`
	CoverImage  *string `json:"cover_image"`
	Category    string  `json:"category"`
	IsPublished bool    `json:"is_published"`
}

type UpsertFAQ struct {
	Question  string `json:"question" binding:"required"`
	Answer    string `json:"answer" binding:"required"`
	Category  string `json:"category"`
	SortOrder int    `json:"sort_order"`
	IsActive  bool   `json:"is_active"`
}

type UpdateSettings struct {
	Settings map[string]string `json:"settings" binding:"required"`
}
