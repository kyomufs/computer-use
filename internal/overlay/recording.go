package overlay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RecordingVersion — версия файла recording.json (индикатор REC в оверлее).
const RecordingVersion = 1

// RecordingIndicator — содержимое recording.json: активная запись, которую
// оверлей показывает постоянной плашкой «REC mm:ss» на :0. Файл лежит рядом с
// overlay.json и читается C++ оверлеем через inotify.
type RecordingIndicator struct {
	Version     int    `json:"version"`
	Active      bool   `json:"active"`
	ID          string `json:"id,omitempty"`
	Screen      string `json:"screen,omitempty"`
	StartedAtMS int64  `json:"started_at_ms,omitempty"`
	Path        string `json:"path,omitempty"`
}

// RecordingPath возвращает путь индикатора записи. CU_OVERLAY_RECORDING
// переопределяет его; по умолчанию recording.json в каталоге overlay.json.
func RecordingPath() string {
	if p := strings.TrimSpace(os.Getenv("CU_OVERLAY_RECORDING")); p != "" {
		return p
	}
	return filepath.Join(filepath.Dir(DefaultPath()), "recording.json")
}

// WriteRecording атомарно пишет recording.json (tmp + rename, 0600).
// Пустой path означает RecordingPath().
func WriteRecording(path string, ind RecordingIndicator) error {
	if strings.TrimSpace(path) == "" {
		path = RecordingPath()
	}
	ind.Version = RecordingVersion
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(ind)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadRecording читает recording.json. Отсутствующий файл — не ошибка:
// возвращается неактивный индикатор.
func ReadRecording(path string) (RecordingIndicator, error) {
	if strings.TrimSpace(path) == "" {
		path = RecordingPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return RecordingIndicator{Version: RecordingVersion}, nil
		}
		return RecordingIndicator{}, err
	}
	var ind RecordingIndicator
	if err := json.Unmarshal(data, &ind); err != nil {
		return RecordingIndicator{}, err
	}
	return ind, nil
}
