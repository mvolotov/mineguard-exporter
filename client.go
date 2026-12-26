package main

import (
    "encoding/json"
    "fmt"
    "io"
    "net/http"
    "time"
)

type Client struct {
    baseURL    string
    token      string
    httpClient *http.Client
}

func NewClient(baseURL, token string) *Client {
    return &Client{
        baseURL:    baseURL,
        token:      token,
        httpClient: &http.Client{Timeout: 15 * time.Second},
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
    req, err := http.NewRequest("GET", c.baseURL+path, nil)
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

    body, _ := io.ReadAll(resp.Body)

    if resp.StatusCode != http.StatusOK {
        var eb errorBody
        json.Unmarshal(body, &eb)
        return fmt.Errorf("api error %d: %s", resp.StatusCode, eb.Error.Message)
    }

    return json.Unmarshal(body, out)
}
