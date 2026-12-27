package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

func NewClient(baseURL, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		baseURL:    baseURL,
		token:      token,
		httpClient: &http.Client{Timeout: timeout},
	}
}

type apiError struct {
	Message string `json:"message"`
	Status  int    `json:"status"`
}

type errorBody struct {
	Error apiError `json:"error"`
}

func (c *Client) get(path string, out interface{}) error {
	return c.do(http.MethodGet, path, out)
}

// post выполняет POST-запрос к API. Нужен для операций, которые что-то
// запускают (например, полная самодиагностика), а не только читают данные.
func (c *Client) post(path string, out interface{}) error {
	return c.do(http.MethodPost, path, out)
}

func (c *Client) do(method, path string, out interface{}) error {
	req, err := http.NewRequest(method, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var eb errorBody
		_ = json.Unmarshal(body, &eb)
		msg := eb.Error.Message
		if msg == "" {
			msg = string(body)
		}
		// Распространённая причина 401 — обрезанный или неверно скопированный
		// ключ. Даём подсказку вместо голого сообщения API.
		if strings.Contains(msg, "Invalid API key format") {
			msg = msg + " (the key is malformed or truncated; copy the full mg_... key from the MineGuard \"API keys\" page)"
		}
		return fmt.Errorf("api error %d: %s", resp.StatusCode, msg)
	}

	return json.Unmarshal(body, out)
}
