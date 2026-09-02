package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Client — Tres Cloud REST API (Bearer token). Resource-named success envelope + error envelope.
type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client
}

func NewClient(endpoint, token string) *Client {
	return &Client{
		Endpoint: endpoint,
		Token:    token,
		HTTP:     &http.Client{Timeout: 90 * time.Second},
	}
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// do — istek gönderir; 2xx dışı → hata zarfını çözüp Go error döndürür. out nil değilse gövde unmarshal edilir.
func (c *Client) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, c.Endpoint+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	data, _ := io.ReadAll(res.Body)

	if res.StatusCode >= 400 {
		var ae apiError
		_ = json.Unmarshal(data, &ae)
		if ae.Error.Message != "" {
			return fmt.Errorf("%s (%s, http %d)", ae.Error.Message, ae.Error.Code, res.StatusCode)
		}
		return fmt.Errorf("http %d: %s", res.StatusCode, string(data))
	}

	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("yanıt çözümlenemedi: %w", err)
		}
	}
	return nil
}

func (c *Client) Get(path string, out any) error      { return c.do(http.MethodGet, path, nil, out) }
func (c *Client) Post(path string, in, out any) error { return c.do(http.MethodPost, path, in, out) }
func (c *Client) Put(path string, in, out any) error  { return c.do(http.MethodPut, path, in, out) }
func (c *Client) Delete(path string) error            { return c.do(http.MethodDelete, path, nil, nil) }

// GetRaw — gövdeyi ham metin döndürür (JSON olmayan uçlar için, ör. kubeconfig application/yaml).
func (c *Client) GetRaw(path string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, c.Endpoint+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)

	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()

	data, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		var ae apiError
		_ = json.Unmarshal(data, &ae)
		if ae.Error.Message != "" {
			return "", fmt.Errorf("%s (%s, http %d)", ae.Error.Message, ae.Error.Code, res.StatusCode)
		}
		return "", fmt.Errorf("http %d", res.StatusCode)
	}
	return string(data), nil
}
