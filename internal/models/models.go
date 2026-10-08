package models

import "time"

type Service struct {
	ID               string            `json:"id"`
	Slug             string            `json:"slug"`
	Name             string            `json:"name"`
	ShortDescription *string           `json:"short_description"`
	Description      *string           `json:"description"`
	Icon             *string           `json:"icon"`
	SortOrder        int               `json:"sort_order"`
	Packages         []ServicePackage  `json:"packages,omitempty"`
}

type ServicePackage struct {
	ID          string  `json:"id"`
	ServiceID   string  `json:"service_id"`
	Name        string  `json:"name"`
	Duration    *string `json:"duration"`
	Price       int64   `json:"price"`
	PriceNote   *string `json:"price_note"`
	Description *string `json:"description"`
	Benefits    *string `json:"benefits"`
	SortOrder   int     `json:"sort_order"`
}

type Testimonial struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Content     string  `json:"content"`
	Rating      int     `json:"rating"`
	ServiceName *string `json:"service_name"`
	MonthYear   *string `json:"month_year"`
	IsFeatured  bool    `json:"is_featured"`
}

type Post struct {
	ID          string     `json:"id"`
	Slug        string     `json:"slug"`
	Title       string     `json:"title"`
	Excerpt     *string    `json:"excerpt"`
	Content     string     `json:"content"`
	CoverImage  *string    `json:"cover_image"`
	Category    string     `json:"category"`
	PublishedAt *time.Time `json:"published_at"`
}

type PostSummary struct {
	ID          string     `json:"id"`
	Slug        string     `json:"slug"`
	Title       string     `json:"title"`
	Excerpt     *string    `json:"excerpt"`
	CoverImage  *string    `json:"cover_image"`
	Category    string     `json:"category"`
	PublishedAt *time.Time `json:"published_at"`
}

type FAQ struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Category string `json:"category"`
}

type InquiryRequest struct {
	Name            string  `json:"name" binding:"required"`
	Phone           string  `json:"phone" binding:"required"`
	Email           *string `json:"email"`
	ServiceInterest *string `json:"service_interest"`
	Message         *string `json:"message"`
	PreferredDate   *string `json:"preferred_date"`
	Source          string  `json:"source"`
}

type SiteSettings map[string]string

type PricelistGroup struct {
	Service  Service          `json:"service"`
	Packages []ServicePackage `json:"packages"`
}

type HomeData struct {
	Settings     SiteSettings  `json:"settings"`
	Services     []Service     `json:"services"`
	Testimonials []Testimonial `json:"testimonials"`
	Posts        []PostSummary `json:"posts"`
}
