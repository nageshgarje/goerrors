package payment

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"example.com/errdemo/apperr"
	"example.com/errdemo/httpx"
)

// Handler exposes the payment endpoints. Handlers stay thin: bind and
// validate input, call the service, and either write the success response or
// hand the error to c.Error. They never choose an error status or build an
// error body: httpx.ErrorHandler does both.
type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Register adds the endpoints to a router group.
func (h *Handler) Register(rg gin.IRoutes) {
	rg.POST("/payments", h.CreatePayment)
	rg.GET("/payments", h.ListPayments)
	rg.GET("/payments/:id", h.GetPayment)
}

// CreatePayment handles POST /payments.
func (h *Handler) CreatePayment(c *gin.Context) {
	var hdr CreatePaymentHeaders
	var req CreatePaymentRequest
	// Bind headers and body, and report every problem from both at once.
	if err := apperr.Join(
		apperr.NewValidationError(c.ShouldBindHeader(&hdr)),
		apperr.NewValidationError(c.ShouldBindJSON(&req)),
	); err != nil {
		_ = c.Error(err)
		return
	}

	p, err := h.svc.CreatePayment(c.Request.Context(), hdr.IdempotencyKey, req)
	if err != nil {
		_ = c.Error(err)
		return
	}
	c.JSON(http.StatusCreated, httpx.SuccessResponse(p))
}

// GetPayment handles GET /payments/:id.
func (h *Handler) GetPayment(c *gin.Context) {
	var uri PaymentURI
	if err := c.ShouldBindUri(&uri); err != nil {
		_ = c.Error(apperr.NewValidationError(err))
		return
	}

	p, err := h.svc.GetPayment(c.Request.Context(), uri.ID)
	if err != nil {
		_ = c.Error(err)
		return
	}
	c.JSON(http.StatusOK, httpx.SuccessResponse(p))
}

// ListPayments handles GET /payments.
func (h *Handler) ListPayments(c *gin.Context) {
	var q ListPaymentsQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		_ = c.Error(apperr.NewValidationError(err))
		return
	}
	c.JSON(http.StatusOK, httpx.SuccessResponse(h.svc.ListPayments(c.Request.Context(), q)))
}
