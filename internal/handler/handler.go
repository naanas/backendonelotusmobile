package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/models"
	"github.com/onelotuspt/api/internal/repository"
)

type Handler struct {
	repo *repository.Repository
}

func New(repo *repository.Repository) *Handler {
	return &Handler{repo: repo}
}

func (h *Handler) Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "onelotus-api"})
}

func (h *Handler) GetHome(c *gin.Context) {
	data, err := h.repo.GetHomeData(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load home data"})
		return
	}
	c.JSON(http.StatusOK, data)
}

func (h *Handler) GetSettings(c *gin.Context) {
	settings, err := h.repo.GetSettings(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load settings"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

func (h *Handler) GetServices(c *gin.Context) {
	services, err := h.repo.GetServices(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load services"})
		return
	}
	c.JSON(http.StatusOK, services)
}

func (h *Handler) GetServiceBySlug(c *gin.Context) {
	slug := c.Param("slug")
	service, err := h.repo.GetServiceBySlug(c.Request.Context(), slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "service not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load service"})
		return
	}
	c.JSON(http.StatusOK, service)
}

func (h *Handler) GetPricelist(c *gin.Context) {
	groups, err := h.repo.GetPricelist(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load pricelist"})
		return
	}
	c.JSON(http.StatusOK, groups)
}

func (h *Handler) GetTestimonials(c *gin.Context) {
	featuredOnly := c.Query("featured") == "true"
	items, err := h.repo.GetTestimonials(c.Request.Context(), featuredOnly)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load testimonials"})
		return
	}
	c.JSON(http.StatusOK, items)
}

func (h *Handler) GetPosts(c *gin.Context) {
	posts, err := h.repo.GetPosts(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load posts"})
		return
	}
	c.JSON(http.StatusOK, posts)
}

func (h *Handler) GetPostBySlug(c *gin.Context) {
	slug := c.Param("slug")
	post, err := h.repo.GetPostBySlug(c.Request.Context(), slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "post not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load post"})
		return
	}
	c.JSON(http.StatusOK, post)
}

func (h *Handler) GetFAQs(c *gin.Context) {
	faqs, err := h.repo.GetFAQs(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load faqs"})
		return
	}
	c.JSON(http.StatusOK, faqs)
}

func (h *Handler) CreateInquiry(c *gin.Context) {
	var req models.InquiryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "details": err.Error()})
		return
	}

	id, err := h.repo.CreateInquiry(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to submit inquiry"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"id":      id,
		"message": "Permintaan booking berhasil dikirim. Tim kami akan segera menghubungi Anda.",
	})
}
