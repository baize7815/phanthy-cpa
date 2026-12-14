package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var upstreamIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,95}$`)

func phanthyModelError(response *http.Response, path string) *rpcError {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 16<<10))
	var envelope struct {
		Error             struct{ Code, Type, Param string }
		Code, Type, Param string
	}
	_ = json.Unmarshal(body, &envelope)
	message := fmt.Sprintf("Phanthy %s 请求失败（HTTP %d）", path, response.StatusCode)
	for _, detail := range []struct{ label, value string }{
		{"错误码", firstIdentifier(envelope.Error.Code, envelope.Code, envelope.Error.Type, envelope.Type)},
		{"参数", firstIdentifier(envelope.Error.Param, envelope.Param)},
		{"请求 ID", firstIdentifier(response.Header.Get("X-Request-Id"), response.Header.Get("Request-Id"), response.Header.Get("X-Phanthy-Request-Id"))},
	} {
		if detail.value != "" {
			message += "，" + detail.label + " " + detail.value
		}
	}
	retryAfter, _ := strconv.Atoi(response.Header.Get("Retry-After"))
	status := response.StatusCode
	if status < 400 {
		status = 502
	}
	return &rpcError{"phanthy_error", message + "。", status, retryAfter}
}

func firstIdentifier(values ...string) string {
	for _, value := range values {
		if upstreamIdentifier.MatchString(value) && !strings.Contains(value, ".eyJ") && !strings.HasPrefix(value, "eyJ") {
			return value
		}
	}
	return ""
}
