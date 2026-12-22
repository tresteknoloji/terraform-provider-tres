package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Client — Tres Cloud REST API (Bearer token). Resource-named success envelope + error envelope.
type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client

	// MaxRetries — 429 (hız sınırı: token başına dakikada 120 istek) için kaç kez yeniden denenir.
	MaxRetries int
	// RetryWait — Retry-After başlığı yoksa ilk bekleme; her denemede ikiye katlanır.
	RetryWait time.Duration
	// PollInterval — hazır olmayan kaynak (provisioning sunucu, creating volume) için yoklama aralığı.
	PollInterval time.Duration
}

// Varsayılan bekleme süreleri; testler kısaltır.
var (
	defaultRetryWait    = 2 * time.Second
	defaultPollInterval = 10 * time.Second
)

func NewClient(endpoint, token string) *Client {
	return &Client{
		Endpoint:     endpoint,
		Token:        token,
		HTTP:         &http.Client{Timeout: 90 * time.Second},
		MaxRetries:   5,
		RetryWait:    defaultRetryWait,
		PollInterval: defaultPollInterval,
	}
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// APIError — 2xx dışı yanıt. StatusCode ile 404 (silinmiş kaynak) diğer hatalardan ayrılır.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s (%s, http %d)", e.Message, e.Code, e.StatusCode)
	}
	return fmt.Sprintf("http %d", e.StatusCode)
}

// IsNotFound — hata API'nin 404'ü mü? Read'ler kaynağı yalnız bu durumda state'ten düşürür;
// ağ hatası, 429 ya da 5xx'te state korunur (yoksa sonraki plan kaynağı yeniden oluşturmaya kalkar).
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound
}

func newAPIError(status int, data []byte) *APIError {
	var ae apiError
	_ = json.Unmarshal(data, &ae)
	e := &APIError{StatusCode: status, Code: ae.Error.Code, Message: ae.Error.Message}
	if e.Message == "" && len(data) > 0 && len(data) < 512 {
		e.Message = string(data)
	}
	return e
}

// send — isteği gönderir; 429'da Retry-After (yoksa üstel bekleme) kadar bekleyip yeniden dener.
func (c *Client) send(method, path string, payload []byte, accept string) ([]byte, error) {
	wait := c.RetryWait
	for attempt := 0; ; attempt++ {
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}
		req, err := http.NewRequest(method, c.Endpoint+path, reader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.Token)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		res, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()

		if res.StatusCode == http.StatusTooManyRequests && attempt < c.MaxRetries {
			d := wait
			if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
				d = time.Duration(s) * time.Second
			}
			time.Sleep(d)
			wait *= 2
			continue
		}
		if res.StatusCode >= 400 {
			return nil, newAPIError(res.StatusCode, data)
		}
		return data, nil
	}
}

// do — JSON istek gönderir; 2xx dışı → *APIError. out nil değilse gövde unmarshal edilir.
func (c *Client) do(method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}

	data, err := c.send(method, path, payload, "application/json")
	if err != nil {
		return err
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
	data, err := c.send(http.MethodGet, path, nil, "")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
