package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/fastly/compute-sdk-go/fsthttp"
)

//go:embed static/index.html
var indexPage []byte

//go:embed static/waf.html
var wafPage []byte

// SignalSciencesResponse represents the structure of the Signal Sciences API response
type SignalSciencesResponse struct {
	Data []Site `json:"data"`
}

// Site represents a Signal Sciences site
type Site struct {
	Name          string `json:"name"`
	DisplayName   string `json:"displayName"`
	AgentLevel    string `json:"agentLevel"`
	BlockHTTPCode int    `json:"blockHTTPCode"`
	Created       string `json:"created"`
}

// ErrorResponse represents an error response
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// The entry point for a Fastly compute application.
func main() {
	// Log service version
	fmt.Println("FASTLY_SERVICE_VERSION:", os.Getenv("FASTLY_SERVICE_VERSION"))

	fsthttp.ServeFunc(func(ctx context.Context, w fsthttp.ResponseWriter, r *fsthttp.Request) {
		// Handle CORS for API endpoints
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

			// Handle preflight OPTIONS requests
			if r.Method == "OPTIONS" {
				w.WriteHeader(fsthttp.StatusOK)
				return
			}
		}

		// Route handling
		switch {
		case r.URL.Path == "/" && r.Method == "GET":
			handleIndex(ctx, w, r)
		case r.URL.Path == "/waf" && r.Method == "GET":
			handleWAF(ctx, w, r)
		case strings.HasPrefix(r.URL.Path, "/api/sigsci/corps/") && r.Method == "GET":
			handleSignalSciencesSites(ctx, w, r)
		case r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" || r.Method == "DELETE":
			// Filter requests that have unexpected methods for non-API endpoints
			if !strings.HasPrefix(r.URL.Path, "/api/") {
				w.WriteHeader(fsthttp.StatusMethodNotAllowed)
				fmt.Fprintf(w, "This method is not allowed\n")
				return
			}
			fallthrough
		default:
			// Catch all other requests and return a 404
			w.WriteHeader(fsthttp.StatusNotFound)
			fmt.Fprintf(w, "The page you requested could not be found\n")
		}
	})
}

// handleIndex serves the main index page
func handleIndex(ctx context.Context, w fsthttp.ResponseWriter, r *fsthttp.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.Copy(w, io.NopCloser(bytes.NewReader(indexPage)))
}

// handleWAF serves the WAF page
func handleWAF(ctx context.Context, w fsthttp.ResponseWriter, r *fsthttp.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.Copy(w, io.NopCloser(bytes.NewReader(wafPage)))
}

// handleSignalSciencesSites proxies requests to the Signal Sciences API
func handleSignalSciencesSites(ctx context.Context, w fsthttp.ResponseWriter, r *fsthttp.Request) {
	// Extract corp name from URL path
	// Path format: /api/sigsci/corps/{corpName}/sites
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) != 5 || pathParts[4] != "sites" {
		writeJSONError(w, fsthttp.StatusBadRequest, "Invalid URL format")
		return
	}

	corpName := pathParts[3]
	if corpName == "" {
		writeJSONError(w, fsthttp.StatusBadRequest, "Corporation name is required")
		return
	}

	// Get API token from Authorization header
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		writeJSONError(w, fsthttp.StatusUnauthorized, "Authorization header is required")
		return
	}

	// Extract token from "Bearer {token}" format
	var apiToken string
	if strings.HasPrefix(authHeader, "Bearer ") {
		apiToken = strings.TrimPrefix(authHeader, "Bearer ")
	} else {
		// Also support direct token without Bearer prefix for compatibility
		apiToken = authHeader
	}

	if apiToken == "" {
		writeJSONError(w, fsthttp.StatusUnauthorized, "API token is required")
		return
	}

	// URL encode the corp name to handle special characters
	encodedCorpName := url.PathEscape(corpName)

	// Create request to Signal Sciences API
	apiURL := "https://dashboard.signalsciences.net/api/v0/corps/" + encodedCorpName + "/sites"

	req, err := fsthttp.NewRequest("GET", apiURL, nil)
	if err != nil {
		fmt.Printf("Error creating request: %v\n", err)
		writeJSONError(w, fsthttp.StatusInternalServerError, "Failed to create API request")
		return
	}

	// Set required headers for Signal Sciences API
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", apiToken))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Fastly-Compute-Go/1.0")

	// Set cache options - don't cache API responses by default
	req.CacheOptions.Pass = true

	// Make the request to Signal Sciences API
	resp, err := req.Send(ctx, "backend_a")
	if err != nil {
		fmt.Printf("Error sending request to Signal Sciences: %v\n", err)
		writeJSONError(w, fsthttp.StatusBadGateway, "Failed to connect to Signal Sciences API")
		return
	}
	defer resp.Body.Close()

	// Read the response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Printf("Error reading response body: %v\n", err)
		writeJSONError(w, fsthttp.StatusInternalServerError, "Failed to read API response")
		return
	}

	// Set response headers
	w.Header().Set("Content-Type", "application/json")

	// Handle different response status codes
	switch resp.StatusCode {
	case fsthttp.StatusOK:
		// Success - validate and forward the response
		var apiResponse SignalSciencesResponse
		if err := json.Unmarshal(bodyBytes, &apiResponse); err != nil {
			fmt.Printf("Error parsing Signal Sciences response: %v\n", err)
			writeJSONError(w, fsthttp.StatusInternalServerError, "Invalid response from Signal Sciences API")
			return
		}

		w.WriteHeader(fsthttp.StatusOK)
		w.Write(bodyBytes)

	case fsthttp.StatusUnauthorized:
		writeJSONError(w, fsthttp.StatusUnauthorized, "Invalid API token or insufficient permissions")

	case fsthttp.StatusNotFound:
		writeJSONError(w, fsthttp.StatusNotFound, "Corporation not found or no access")

	case fsthttp.StatusForbidden:
		writeJSONError(w, fsthttp.StatusForbidden, "Access denied to this corporation")

	case fsthttp.StatusTooManyRequests:
		writeJSONError(w, fsthttp.StatusTooManyRequests, "Rate limit exceeded. Please try again later")

	default:
		// Forward other error responses from Signal Sciences
		fmt.Printf("Signal Sciences API returned status %d: %s\n", resp.StatusCode, string(bodyBytes))
		w.WriteHeader(resp.StatusCode)
		w.Write(bodyBytes)
	}
}

// writeJSONError writes a JSON error response
func writeJSONError(w fsthttp.ResponseWriter, statusCode int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	errorResponse := ErrorResponse{
		Error:   fsthttp.StatusText(statusCode),
		Message: message,
	}

	if jsonBytes, err := json.Marshal(errorResponse); err == nil {
		w.Write(jsonBytes)
	} else {
		// Fallback to simple JSON if marshaling fails
		fmt.Fprintf(w, `{"error":"%s","message":"%s"}`, fsthttp.StatusText(statusCode), message)
	}
}
