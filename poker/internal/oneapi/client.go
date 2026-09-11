package oneapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

type Result struct {
	Status  string
	Message string
}

type User struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Quota    int64  `json:"quota"`
}

func New(baseURL, adminToken string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), token: adminToken,
		http: &http.Client{Timeout: 12 * time.Second},
	}
}

func (c *Client) Configured() bool { return c.baseURL != "" && c.token != "" }

func (c *Client) Health(ctx context.Context) error {
	if c.baseURL == "" {
		return ErrUnconfigured
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/status", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("one api health HTTP %d", resp.StatusCode)
	}
	return nil
}

func (c *Client) LookupUser(ctx context.Context, userID int) (User, error) {
	if !c.Configured() {
		return User{}, ErrUnconfigured
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/user/%d", c.baseURL, userID), nil)
	req.Header.Set("Authorization", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return User{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return User{}, fmt.Errorf("One API HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    User   `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return User{}, err
	}
	if !envelope.Success || envelope.Data.ID != userID {
		if envelope.Message == "" {
			envelope.Message = "One API 用户不存在"
		}
		return User{}, errors.New(envelope.Message)
	}
	return envelope.Data, nil
}

func (c *Client) Issue(ctx context.Context, userID int, amount int64, orderID string) Result {
	if c.baseURL == "" || c.token == "" {
		return Result{Status: "simulated", Message: "One API credentials are not configured; issuance simulated"}
	}
	payload, _ := json.Marshal(map[string]any{
		"user_id": userID, "quota": amount, "remark": "ai-poker redemption " + orderID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/topup", bytes.NewReader(payload))
	if err != nil {
		return Result{Status: "rejected", Message: err.Error()}
	}
	req.Header.Set("Authorization", c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AI-Poker-Order", orderID)
	resp, err := c.http.Do(req)
	if err != nil {
		// One API does not implement idempotency keys. A transport failure can
		// happen after it applied the top-up, so automatic retry is unsafe.
		return Result{Status: "needs_review", Message: "One API result is uncertain: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{Status: "rejected", Message: fmt.Sprintf("One API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))}
	}
	var envelope struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Result{Status: "needs_review", Message: "One API returned an unreadable success response"}
	}
	if !envelope.Success {
		if envelope.Message == "" {
			envelope.Message = "One API rejected the top-up"
		}
		return Result{Status: "rejected", Message: envelope.Message}
	}
	return Result{Status: "issued", Message: "Quota issued by One API"}
}

var ErrUnconfigured = errors.New("one api is not configured")
