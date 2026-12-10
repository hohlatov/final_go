package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
)

// maxBodyBytes — максимальный размер тела запроса.
const maxBodyBytes = 1 << 20 // 1 МБ

// ErrorResponse — единый формат ошибки: {"error": "..."}.
type ErrorResponse struct {
	Error string `json:"error"`
}

// writeJSON сериализует v и пишет ответ с указанным статусом.
// JSON сначала собирается в буфер: если сериализация не удалась,
// клиент получит корректную 500, а не обрезанный ответ со статусом 200.
func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // «<token>» в тексте ошибки, а не «\u003ctoken\u003e»
	if err := enc.Encode(v); err != nil {
		log.Printf("ошибка сериализации ответа: %v", err)
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":"internal server error"}` + "\n")
	}
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// writeError пишет ошибку в едином формате.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}

// requestError — ошибка разбора запроса с HTTP-статусом.
type requestError struct {
	status int
	msg    string
}

func (e *requestError) Error() string { return e.msg }

func badRequest(format string, args ...any) *requestError {
	return &requestError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

// Что ожидается в теле запроса — для текста ошибок.
const (
	jsonObject = "JSON-объект"
	jsonArray  = "JSON-массив"
)

// decodeJSON читает тело запроса (один JSON-объект) в dst. Неизвестные поля,
// лишние данные после объекта и слишком большие тела считаются ошибкой клиента.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) *requestError {
	return decodeBody(w, r, dst, jsonObject)
}

// decodeJSONArray читает тело запроса — JSON-массив — в dst (срез) по тем же правилам.
func decodeJSONArray(w http.ResponseWriter, r *http.Request, dst any) *requestError {
	return decodeBody(w, r, dst, jsonArray)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, kind string) *requestError {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return describeDecodeError(err, kind)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return badRequest("тело запроса должно содержать один %s", kind)
	}
	return nil
}

// describeDecodeError переводит ошибки encoding/json в понятные клиенту сообщения.
func describeDecodeError(err error, kind string) *requestError {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var maxErr *http.MaxBytesError

	switch {
	case errors.Is(err, io.EOF):
		return badRequest("тело запроса пустое, ожидается %s", kind)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return badRequest("некорректный JSON: тело обрывается раньше конца")
	case errors.As(err, &syntaxErr):
		return badRequest("некорректный JSON на позиции %d: %v", syntaxErr.Offset, err)
	case errors.As(err, &typeErr):
		if typeErr.Field == "" {
			return badRequest("ожидается %s, получено %s", kind, typeErr.Value)
		}
		// Для массива путь начинается с индекса элемента: "2.amount".
		where, field := "", typeErr.Field
		if idx, rest, ok := strings.Cut(field, "."); ok {
			if n, err := strconv.Atoi(idx); err == nil {
				where, field = fmt.Sprintf("элемент %d: ", n), rest
			}
		}
		return badRequest("%sполе %q должно иметь тип %s, получено %s", where, field, jsonTypeName(typeErr.Type.Kind().String()), typeErr.Value)
	case errors.As(err, &maxErr):
		return &requestError{
			status: http.StatusRequestEntityTooLarge,
			msg:    fmt.Sprintf("тело запроса больше %d байт", maxErr.Limit),
		}
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return badRequest("неизвестное поле %s", strings.TrimPrefix(err.Error(), "json: unknown field "))
	default:
		return badRequest("не удалось прочитать тело запроса: %v", err)
	}
}

// jsonTypeName показывает тип Go так, как его видит клиент JSON API.
func jsonTypeName(kind string) string {
	switch kind {
	case "float64", "float32", "int", "int64", "int32":
		return "number"
	case "string":
		return "string"
	default:
		return kind
	}
}
