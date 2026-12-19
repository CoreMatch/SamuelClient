package services

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"

	"HRPMLW/internal/models"
)

type textureAPIEnvelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

// ProfileTextureBinding is one bound skin or cape reference.
type ProfileTextureBinding struct {
	URL  string `json:"url"`
	Hash string `json:"hash"`
}

// ProfileTextureState is the authoritative texture state of one profile.
type ProfileTextureState struct {
	ID        string                           `json:"id"`
	Name      string                           `json:"name"`
	Model     string                           `json:"model"`
	IsDefault bool                             `json:"is_default"`
	Textures  map[string]ProfileTextureBinding `json:"textures"`
}

// FetchProfileTextures returns the typed profile texture state for a granted
// Armorial desktop token.
func (a *AuthService) FetchProfileTextures(accessToken string) ([]ProfileTextureState, error) {
	if accessToken == "" {
		return nil, fmt.Errorf("Yggdrasil access token is required")
	}
	baseURL := strings.TrimSuffix(HRPAuthBaseURL, "/")
	req, err := http.NewRequest(http.MethodPost, baseURL+"/texture/get", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Yggdrasil API request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read Yggdrasil API response: %w", err)
	}
	var envelope textureAPIEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("Yggdrasil API returned an invalid response (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || !envelope.Success {
		message := envelope.Message
		if message == "" {
			message = envelope.Error
		}
		if message == "" {
			message = fmt.Sprintf("Yggdrasil API request failed (HTTP %d)", resp.StatusCode)
		}
		return nil, fmt.Errorf("%s", message)
	}
	var data struct {
		Profiles []ProfileTextureState `json:"profiles"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, fmt.Errorf("parse Yggdrasil API response: %w", err)
	}
	return data.Profiles, nil
}

// FetchTextureAsset downloads one bound texture through the Yggdrasil API.
func (a *AuthService) FetchTextureAsset(hash string) ([]byte, error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if len(hash) != 64 {
		return nil, fmt.Errorf("invalid texture hash")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return nil, fmt.Errorf("invalid texture hash")
	}
	baseURL := strings.TrimSuffix(HRPAuthBaseURL, "/")
	resp, err := a.client.Get(baseURL + "/textures/" + hash)
	if err != nil {
		return nil, fmt.Errorf("texture download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("texture download failed (HTTP %d)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
	if err != nil {
		return nil, fmt.Errorf("read texture: %w", err)
	}
	if len(data) == 0 || len(data) > 2*1024*1024 {
		return nil, fmt.Errorf("invalid texture size")
	}
	if !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return nil, fmt.Errorf("texture is not a PNG image")
	}
	return data, nil
}

// GetHRPAuthTextures returns the authenticated account's current profile
// texture bindings from the Yggdrasil business API.
func (a *AuthService) GetHRPAuthTextures(yggdrasilAccessToken string) *models.ApiResponse {
	if yggdrasilAccessToken == "" {
		return &models.ApiResponse{Success: false, Error: "Yggdrasil access token is required"}
	}
	baseURL := strings.TrimSuffix(HRPAuthBaseURL, "/")
	req, err := http.NewRequest(http.MethodPost, baseURL+"/texture/get", nil)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+yggdrasilAccessToken)
	req.Header.Set("Accept", "application/json")
	result := a.doTextureRequest(req)
	if data, ok := result.Data.(map[string]interface{}); result.Success && ok {
		data["textureDownloadBaseUrl"] = baseURL + "/textures/"
	}
	return result
}

// UploadHRPAuthTexture uploads and activates a PNG texture for a profile.
func (a *AuthService) UploadHRPAuthTexture(yggdrasilAccessToken, profileID, textureType, model, fileName string, imageData []byte) *models.ApiResponse {
	if yggdrasilAccessToken == "" || !validYggdrasilProfileID(profileID) {
		return &models.ApiResponse{Success: false, Error: "Yggdrasil access token and a valid profile id are required"}
	}
	if textureType != "skin" && textureType != "cape" {
		return &models.ApiResponse{Success: false, Error: "texture type must be skin or cape"}
	}
	if len(imageData) == 0 || len(imageData) > 2*1024*1024 {
		return &models.ApiResponse{Success: false, Error: "PNG file must be between 1 byte and 2 MiB"}
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("type", textureType); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if textureType == "skin" && model != "" {
		if model != "default" && model != "slim" {
			return &models.ApiResponse{Success: false, Error: "skin model must be default or slim"}
		}
		if err := writer.WriteField("model", model); err != nil {
			return &models.ApiResponse{Success: false, Error: err.Error()}
		}
	}

	if fileName == "" {
		fileName = "texture.png"
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{
		"name": "file", "filename": filepath.Base(fileName),
	}))
	header.Set("Content-Type", "image/png")
	part, err := writer.CreatePart(header)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if _, err := part.Write(imageData); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	if err := writer.Close(); err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}

	url := strings.TrimSuffix(HRPAuthBaseURL, "/") + "/texture/upload/" + profileID
	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+yggdrasilAccessToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	return a.doTextureRequest(req)
}

// DeleteHRPAuthTexture removes the active skin or cape binding from a profile.
func (a *AuthService) DeleteHRPAuthTexture(yggdrasilAccessToken, profileID, textureType string) *models.ApiResponse {
	if yggdrasilAccessToken == "" || !validYggdrasilProfileID(profileID) {
		return &models.ApiResponse{Success: false, Error: "Yggdrasil access token and a valid profile id are required"}
	}
	if textureType != "skin" && textureType != "cape" {
		return &models.ApiResponse{Success: false, Error: "texture type must be skin or cape"}
	}
	url := strings.TrimSuffix(HRPAuthBaseURL, "/") + "/texture/delete/" + profileID + "/" + textureType
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+yggdrasilAccessToken)
	req.Header.Set("Accept", "application/json")
	return a.doTextureRequest(req)
}

func validYggdrasilProfileID(profileID string) bool {
	normalized := strings.ReplaceAll(profileID, "-", "")
	if len(normalized) != 32 {
		return false
	}
	_, err := hex.DecodeString(normalized)
	return err == nil
}

func (a *AuthService) doTextureRequest(req *http.Request) *models.ApiResponse {
	resp, err := a.client.Do(req)
	if err != nil {
		return &models.ApiResponse{Success: false, Error: "Yggdrasil API request failed: " + err.Error()}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return &models.ApiResponse{Success: false, Error: "read Yggdrasil API response: " + err.Error()}
	}
	var envelope textureAPIEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return &models.ApiResponse{Success: false, Error: fmt.Sprintf("Yggdrasil API returned an invalid response (HTTP %d)", resp.StatusCode)}
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || !envelope.Success {
		message := envelope.Message
		if message == "" {
			message = envelope.Error
		}
		if message == "" {
			message = fmt.Sprintf("Yggdrasil API request failed (HTTP %d)", resp.StatusCode)
		}
		return &models.ApiResponse{Success: false, Error: message}
	}

	var data interface{}
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			return &models.ApiResponse{Success: false, Error: "parse Yggdrasil API response: " + err.Error()}
		}
	}
	return &models.ApiResponse{Success: true, Data: data}
}
