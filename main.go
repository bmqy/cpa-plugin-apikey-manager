package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
    void* ptr;
    size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
    uint32_t abi_version;
    void* host_ctx;
    cliproxy_host_call_fn call;
    cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
    uint32_t abi_version;
    cliproxy_plugin_call_fn call;
    cliproxy_plugin_free_fn free_buffer;
    cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;
extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);

static const cliproxy_host_api* stored_host;

static void store_host_api(const cliproxy_host_api* host) {
    stored_host = host;
}
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unsafe"
)

const (
	abiVersion    uint32 = 1
	schemaVersion uint32 = 3
	pluginID             = "api-key-manager"
	pluginName           = "API Key 管理器"
	// 宿主以插件文件名（去掉扩展名与 -v<版本> 后缀）作为资源路由 ID，
	// 因此资源路径必须按请求实际包含的插件实例 ID 匹配，不能假定等于 pluginID。
	resourceBasePrefix = "/v0/resource/plugins/"
	dashboardPath      = "/dashboard"
)

var pluginVersion = "0.1.13"

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeError  `json:"error,omitempty"`
}

type envelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type registration struct {
	SchemaVersion uint32                   `json:"schema_version"`
	Metadata      metadata                 `json:"metadata"`
	Capabilities  registrationCapabilities `json:"capabilities"`
}

type metadata struct {
	Name             string        `json:"Name"`
	Version          string        `json:"Version"`
	Author           string        `json:"Author"`
	GitHubRepository string        `json:"GitHubRepository"`
	Logo             string        `json:"Logo"`
	ConfigFields     []configField `json:"ConfigFields"`
}

type configField struct {
	Name        string `json:"Name"`
	Type        string `json:"Type"`
	Description string `json:"Description"`
}

type registrationCapabilities struct {
	ManagementAPI bool `json:"management_api"`
}

type managementRegistration struct {
	Resources []managementResource `json:"resources,omitempty"`
}

type managementResource struct {
	Path        string `json:"Path"`
	Menu        string `json:"Menu"`
	Description string `json:"Description"`
}

type managementRequest struct {
	Method string      `json:"Method"`
	Path   string      `json:"Path"`
	Header http.Header `json:"Headers"`
	Query  interface{} `json:"Query"`
	Body   []byte      `json:"Body"`
}

type managementResponse struct {
	StatusCode int         `json:"StatusCode"`
	Headers    http.Header `json:"Headers"`
	Body       []byte      `json:"Body"`
}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	C.store_host_api(host)
	plugin.abi_version = C.uint32_t(abiVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required"))
		return 1
	}

	var requestBytes []byte
	if request != nil && requestLen > 0 {
		requestBytes = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	raw, err := handleMethod(C.GoString(method), requestBytes)
	if err != nil {
		writeResponse(response, errorEnvelope("plugin_error", err.Error()))
		return 1
	}
	writeResponse(response, raw)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, length C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
	_ = length
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		return okEnvelope(pluginRegistration())
	case "management.register":
		return okEnvelope(managementRegistration{
			Resources: []managementResource{{
				Path:        "/dashboard",
				Menu:        pluginName,
				Description: "在 CLIProxyAPI 管理中心查看、添加、编辑和删除代理 API Key，并维护名称备注。",
			}},
		})
	case "management.handle":
		return handleManagement(request)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func pluginRegistration() registration {
	return registration{
		SchemaVersion: schemaVersion,
		Metadata: metadata{
			Name:             pluginName,
			Version:          pluginVersion,
			Author:           "bmqy",
			GitHubRepository: "https://github.com/bmqy/cpa-plugin-apikey-manager",
			Logo:             "",
			ConfigFields: []configField{{
				Name:        "api_key_metadata",
				Type:        "object",
				Description: "按 API Key 的 SHA-256 索引保存名称和备注，不保存 API Key 明文。",
			}},
		},
		Capabilities: registrationCapabilities{ManagementAPI: true},
	}
}

func handleManagement(raw []byte) ([]byte, error) {
	var request managementRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, fmt.Errorf("解析管理页面请求失败: %w", err)
		}
	}

	path := strings.TrimSpace(request.Path)
	if isDashboardPath(path) {
		return okEnvelope(managementResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:       []byte(indexHTML),
		})
	}
	return okEnvelope(managementResponse{
		StatusCode: http.StatusNotFound,
		Headers:    http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
		Body:       []byte("not found"),
	})
}

// isDashboardPath reports whether path addresses this plugin's dashboard resource.
// The host registers resources under its own plugin instance ID, which is derived
// from the plugin file name (for example api-key-manager_0.1.11_linux_amd64), so
// accept any instance ID segment as long as the leaf path matches.
func isDashboardPath(path string) bool {
	if path == "" {
		return false
	}
	if path == pluginID+dashboardPath || path == dashboardPath {
		return true
	}
	for _, prefix := range []string{resourceBasePrefix, "/plugins/"} {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		rest := strings.TrimPrefix(path, prefix)
		instanceID, leaf, ok := strings.Cut(rest, "/")
		if !ok || strings.TrimSpace(instanceID) == "" {
			continue
		}
		if strings.Contains(instanceID, "..") || strings.ContainsAny(instanceID, " \t\r\n\\") {
			continue
		}
		if strings.Trim(leaf, "/") == strings.TrimPrefix(dashboardPath, "/") {
			return true
		}
	}
	return false
}

func okEnvelope(result interface{}) ([]byte, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{OK: true, Result: raw})
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{Code: code, Message: message}})
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}

const indexHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>API Key 管理器</title>
<style>
:root{color-scheme:light;--bg-secondary:#efece5;--bg-primary:#fbfaf6;--bg-tertiary:#e9e6de;--bg-hover:#e3dfd6;--bg-quinary:#f5f3ee;--bg-error-light:rgba(196,58,44,.08);--sidebar-bg:#e8e5dd;--floating-surface:#fff;--floating-shadow:0 12px 28px rgb(22 22 26 / .12);--text-primary:#16161a;--text-secondary:#4d4c52;--text-tertiary:#6a6970;--text-quaternary:#a09ea4;--text-muted:var(--text-tertiary);--border-color:#e0dcd2;--border-secondary:var(--border-color);--border-primary:#cdc8bc;--border-hover:#bdb7aa;--primary-color:#0e3f66;--primary-hover:#15507f;--primary-active:#0a3051;--primary-solid:var(--primary-color);--primary-solid-hover:var(--primary-hover);--primary-contrast:#fff;--success-color:#1b7d52;--warning-color:#b45309;--error-color:#c43a2c;--danger-color:var(--error-color);--success-badge-bg:rgba(27,125,82,.1);--success-badge-text:#165f3f;--success-badge-border:rgba(27,125,82,.32);--failure-badge-bg:rgba(196,58,44,.1);--failure-badge-text:#9e2e22;--failure-badge-border:rgba(196,58,44,.32);--warning-bg:rgba(180,83,9,.1);--warning-border:rgba(180,83,9,.32);--warning-text:#8a4005;--count-badge-bg:color-mix(in srgb,var(--primary-color) 10%,transparent);--count-badge-text:var(--primary-color);--destructive-10:color-mix(in srgb,var(--error-color) 10%,transparent);--shadow:0 1px 2px 0 rgb(22 22 26 / .05);--shadow-lg:0 10px 20px -4px rgb(22 22 26 / .1);--radius-sm:4px;--radius-md:8px;--radius-lg:12px;--radius-full:9999px;--transition-fast:150ms ease;--transition-normal:300ms ease;--ease-out-strong:cubic-bezier(.23,1,.32,1);--font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","Roboto","Oxygen","Ubuntu","Cantarell","Fira Sans","Droid Sans","Helvetica Neue",sans-serif;--font-mono:ui-monospace,"SF Mono","Cascadia Mono","JetBrains Mono","Fira Code",Menlo,Consolas,"Liberation Mono",monospace}
:root[data-theme="white"]{color-scheme:light;--bg-secondary:#fff;--bg-primary:#fff;--bg-tertiary:#f5f5f5;--bg-hover:#efefef;--bg-quinary:#fff;--bg-error-light:rgba(196,58,44,.07);--border-color:#e6e6e6;--border-primary:#d9d9d9;--border-hover:#c6c6c6;--primary-color:#0e3f66;--primary-hover:#15507f;--primary-active:#0a3051;--primary-solid:var(--primary-color);--primary-solid-hover:var(--primary-hover);--primary-contrast:#fff;--success-color:#1b7d52;--error-color:#c43a2c;--danger-color:var(--error-color);--success-badge-bg:rgba(27,125,82,.08);--success-badge-text:#165f3f;--success-badge-border:rgba(27,125,82,.3);--failure-badge-bg:rgba(196,58,44,.08);--failure-badge-text:#9e2e22;--failure-badge-border:rgba(196,58,44,.3);--count-badge-bg:color-mix(in srgb,var(--primary-color) 9%,transparent);--count-badge-text:var(--primary-color);--shadow:0 1px 2px 0 rgb(22 22 26 / .06);--shadow-lg:0 10px 20px -4px rgb(22 22 26 / .1)}
:root[data-theme="dark"]{color-scheme:dark;--bg-secondary:#151412;--bg-primary:#16171b;--bg-tertiary:#1f2025;--bg-hover:#26272e;--bg-quinary:#121317;--bg-error-light:rgba(238,106,88,.14);--sidebar-bg:#0a0b0d;--floating-surface:#1f2026;--floating-shadow:0 14px 32px rgba(0,0,0,.5);--text-primary:#eeeef2;--text-secondary:#adaeb8;--text-tertiary:#858794;--text-quaternary:#565865;--border-color:#2a2b32;--border-primary:#383a44;--border-hover:#4a4d59;--primary-color:#5fa8de;--primary-hover:#7bbbe8;--primary-active:#9ccbee;--primary-solid:#1d5f8f;--primary-solid-hover:#246ea4;--primary-contrast:#f1f7fc;--success-color:#3fb67f;--warning-color:#eda93a;--error-color:#ee6a58;--danger-color:var(--error-color);--success-badge-bg:rgba(63,182,127,.14);--success-badge-text:#73d0a4;--success-badge-border:rgba(63,182,127,.4);--failure-badge-bg:rgba(238,106,88,.16);--failure-badge-text:#f59a8c;--failure-badge-border:rgba(238,106,88,.42);--warning-bg:rgba(237,169,58,.14);--warning-border:rgba(237,169,58,.4);--warning-text:#f4c473;--count-badge-bg:color-mix(in srgb,var(--primary-color) 18%,transparent);--count-badge-text:var(--primary-active);--destructive-10:color-mix(in srgb,var(--error-color) 14%,transparent);--shadow:0 1px 3px 0 rgb(0 0 0 / .35);--shadow-lg:0 10px 20px -4px rgb(0 0 0 / .4)}
@media(prefers-color-scheme:dark){:root:not([data-theme]){color-scheme:dark;--bg-secondary:#151412;--bg-primary:#16171b;--bg-tertiary:#1f2025;--bg-hover:#26272e;--bg-quinary:#121317;--text-primary:#eeeef2;--text-secondary:#adaeb8;--text-tertiary:#858794;--text-quaternary:#565865;--border-color:#2a2b32;--border-primary:#383a44;--border-hover:#4a4d59;--primary-color:#5fa8de;--primary-hover:#7bbbe8;--primary-active:#9ccbee;--primary-solid:#1d5f8f;--primary-solid-hover:#246ea4;--primary-contrast:#f1f7fc;--success-color:#3fb67f;--warning-color:#eda93a;--error-color:#ee6a58;--danger-color:var(--error-color);--success-badge-bg:rgba(63,182,127,.14);--success-badge-text:#73d0a4;--success-badge-border:rgba(63,182,127,.4);--failure-badge-bg:rgba(238,106,88,.16);--failure-badge-text:#f59a8c;--failure-badge-border:rgba(238,106,88,.42);--count-badge-bg:color-mix(in srgb,var(--primary-color) 18%,transparent);--count-badge-text:var(--primary-active);--destructive-10:color-mix(in srgb,var(--error-color) 14%,transparent);--shadow:0 1px 3px 0 rgb(0 0 0 / .35);--shadow-lg:0 10px 20px -4px rgb(0 0 0 / .4)}}
*,*::before,*::after{box-sizing:border-box;margin:0;padding:0}
html,body{height:100%;width:100%}
body{margin:0;background:var(--bg-secondary);color:var(--text-primary);font-family:var(--font-family);font-size:14px;line-height:1.5;-webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale}
button,input,textarea,select{font:inherit}
::-webkit-scrollbar{width:8px;height:8px}
::-webkit-scrollbar-track{background:var(--bg-secondary)}
::-webkit-scrollbar-thumb{background:var(--border-color);border-radius:var(--radius-full)}
::-webkit-scrollbar-thumb:hover{background:var(--border-hover)}
.page{width:100%;min-height:100%;max-width:100%;padding:70px clamp(20px,3vw,48px) 40px;display:flex;flex-direction:column;gap:20px;overflow-x:hidden}
.page-header{display:flex;min-width:0;flex-direction:column;gap:6px}
.page-title{margin:0;color:var(--text-primary);font-size:28px;font-weight:700;line-height:1.15;letter-spacing:-.02em}
.summary-line{display:flex;min-width:0;flex-wrap:wrap;align-items:center;gap:4px 10px;color:var(--text-secondary);font-size:13px;line-height:1.5;font-variant-numeric:tabular-nums}
.summary-item{display:inline-flex;min-width:0;align-items:center;gap:7px;max-width:100%}
.summary-item.conn{white-space:nowrap}
.summary-dot{width:7px;height:7px;flex-shrink:0;border-radius:50%;background:var(--text-quaternary);transition:background-color 200ms ease}
.summary-dot.on{background:var(--success-color)}
.summary-dot.err{background:var(--error-color)}
.summary-sep{color:var(--text-quaternary);user-select:none}
.card{min-width:0;max-width:100%;background:var(--bg-primary);border:1px solid var(--border-color);border-radius:var(--radius-lg);box-shadow:var(--shadow);padding:24px}
.card-header{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:16px}
.card-title-group{display:flex;align-items:center;gap:10px;min-width:0;flex-wrap:wrap}
.card-title{margin:0;font-size:18px;font-weight:700;color:var(--text-primary);line-height:1.3}
.count-badge{display:inline-flex;align-items:center;padding:2px 9px;border-radius:var(--radius-full);background:var(--count-badge-bg);color:var(--count-badge-text);font-size:12px;font-weight:600;font-variant-numeric:tabular-nums;white-space:nowrap}
.actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.auth-row{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:10px;align-items:stretch}
.auth-row input{min-width:0}
.field{display:flex;flex-direction:column;gap:6px}
.field label{font-size:13.5px;font-weight:600;color:var(--text-primary)}
.field small,.hint{color:var(--text-tertiary);font-size:12.5px;line-height:1.5}
.hint{margin-top:14px}
.input-actions{display:flex;gap:8px;align-items:center}
.input-actions input{flex:1;min-width:0}
input,textarea{width:100%;border:1px solid var(--border-color);border-radius:var(--radius-md);padding:10px 12px;background:var(--bg-secondary);color:var(--text-primary);transition:border-color var(--transition-fast),box-shadow var(--transition-fast)}
input::placeholder,textarea::placeholder{color:var(--text-tertiary)}
input:hover,textarea:hover{border-color:var(--border-hover)}
input:focus,textarea:focus{outline:none;border-color:var(--primary-color);box-shadow:0 0 0 3px color-mix(in srgb,var(--primary-color) 20%,transparent)}
textarea{min-height:80px;resize:vertical}
button{display:inline-flex;align-items:center;justify-content:center;gap:6px;border:1px solid transparent;border-radius:var(--radius-md);padding:10px 14px;background:var(--primary-solid);color:var(--primary-contrast);cursor:pointer;font-size:14px;font-weight:600;line-height:1.2;white-space:nowrap;transition:background-color var(--transition-fast),border-color var(--transition-fast),color var(--transition-fast),opacity var(--transition-fast)}
button:hover{background:var(--primary-solid-hover);border-color:var(--primary-solid-hover)}
button:focus-visible{outline:none;box-shadow:0 0 0 2px color-mix(in srgb,var(--primary-color) 28%,transparent)}
button:disabled{opacity:.6;cursor:not-allowed}
button.secondary{background:var(--bg-tertiary);border-color:var(--border-color);color:var(--text-primary)}
button.secondary:hover{background:var(--bg-hover);border-color:var(--border-hover)}
button.ghost{background:transparent;border-color:transparent;color:var(--text-secondary);padding:6px 10px;font-size:13px;font-weight:500}
button.ghost:hover{background:var(--bg-tertiary);border-color:transparent;color:var(--text-primary)}
button.ghost.delete:hover,button.ghost.delete:focus-visible{background:var(--destructive-10);color:var(--error-color)}
button.danger{background:var(--danger-color);border-color:var(--danger-color);color:#fff}
button.danger:hover{background:color-mix(in srgb,var(--danger-color) 88%,#000);border-color:color-mix(in srgb,var(--danger-color) 88%,#000)}
button.sm{padding:7px 11px;font-size:13px}
button.link{background:transparent;border-color:transparent;color:var(--primary-color);padding:2px 6px;font-size:12px;font-weight:500;border-radius:var(--radius-sm)}
button.link:hover{background:var(--count-badge-bg);border-color:transparent;color:var(--primary-hover)}
.status{margin-top:10px;min-height:20px;color:var(--text-secondary);font-size:13px;display:flex;align-items:center}
.status:empty{display:none}
.status.error{background:var(--failure-badge-bg);border:1px solid var(--failure-badge-border);border-radius:var(--radius-md);padding:8px 12px;color:var(--failure-badge-text)}
.status.ok{background:var(--success-badge-bg);border:1px solid var(--success-badge-border);border-radius:var(--radius-md);padding:8px 12px;color:var(--success-badge-text)}
.toolbar{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:16px}
.search-wrap{position:relative;flex:1 1 280px;max-width:360px;min-width:0}
.search-wrap svg{position:absolute;left:11px;top:50%;transform:translateY(-50%);width:15px;height:15px;color:var(--text-tertiary);pointer-events:none}
.search-wrap input{padding-left:34px;padding-top:8px;padding-bottom:8px;font-size:13.5px}
.table-wrap{max-width:100%;overflow-x:auto;border-top:1px solid var(--border-color)}
table{width:100%;border-collapse:collapse;min-width:680px}
th,td{text-align:left;padding:12px 10px;border-bottom:1px solid var(--border-color);vertical-align:middle}
th{color:var(--text-tertiary);font-size:12px;font-weight:600;white-space:nowrap;padding-top:10px;padding-bottom:10px;background:transparent}
tbody tr{transition:background-color var(--transition-fast)}
tbody tr:hover{background:var(--bg-quinary)}
tbody tr:last-child td{border-bottom:0}
.col-idx{width:52px;color:var(--text-tertiary);font-family:var(--font-mono);font-size:12px;font-variant-numeric:tabular-nums;white-space:nowrap}
.col-key{width:34%}
.col-name{width:20%;font-weight:600;color:var(--text-primary)}
.col-remark{color:var(--text-secondary)}
.col-actions{width:1%;white-space:nowrap;text-align:right}
th.col-actions{text-align:right}
.key-cell{display:inline-flex;align-items:center;gap:6px;flex-wrap:wrap;max-width:100%}
.key{font-family:var(--font-mono);font-size:12.5px;color:var(--text-primary);word-break:break-all}
.muted{color:var(--text-tertiary)}
.row-actions{display:inline-flex;align-items:center;justify-content:flex-end;gap:2px;margin-right:-10px;white-space:nowrap}
.empty-cell{padding:24px 0!important;border-bottom:0!important}
tbody tr:hover .empty-cell{background:transparent}
.empty-state{border:1px dashed var(--border-color);border-radius:var(--radius-lg);padding:24px;background:var(--bg-secondary);display:flex;align-items:center;gap:16px}
.empty-icon{width:40px;height:40px;flex:0 0 40px;border-radius:var(--radius-full);border:1.5px solid var(--border-color);display:inline-flex;align-items:center;justify-content:center;color:var(--text-tertiary)}
.empty-icon svg{width:19px;height:19px;display:block}
.empty-title{font-weight:600;font-size:14px;color:var(--text-primary)}
.empty-desc{color:var(--text-secondary);font-size:13px;margin-top:2px}
.modal-backdrop{position:fixed;inset:0;background:rgba(0,0,0,.38);display:none;align-items:center;justify-content:center;padding:24px;z-index:2000}
.modal-backdrop.show{display:flex;animation:overlay-in 180ms ease-out}
.modal{width:min(540px,100%);max-height:90vh;background:var(--bg-primary);border:1px solid var(--border-color);border-radius:var(--radius-lg);box-shadow:var(--shadow-lg);display:flex;flex-direction:column;overflow:hidden;position:relative;animation:modal-in 220ms var(--ease-out-strong)}
.modal-close-floating{position:absolute;top:12px;right:12px;width:32px;height:32px;padding:0;background:var(--bg-secondary);border:1px solid var(--border-color);color:var(--text-secondary);border-radius:var(--radius-full);z-index:10}
.modal-close-floating:hover{background:var(--bg-tertiary);border-color:var(--border-hover);color:var(--text-primary)}
.modal-close-floating svg{width:16px;height:16px;display:block}
.modal-header{display:flex;align-items:center;padding:16px 52px 16px 24px;border-bottom:1px solid var(--border-color)}
.modal-header h2{margin:0;font-size:18px;font-weight:700;color:var(--text-primary)}
.modal-body{padding:24px;display:flex;flex-direction:column;gap:16px;overflow:auto;max-height:65vh}
.modal-actions{padding:14px 24px;border-top:1px solid var(--border-color);display:flex;justify-content:flex-end;gap:8px;background:var(--bg-primary)}
@keyframes overlay-in{from{opacity:0}to{opacity:1}}
@keyframes modal-in{from{opacity:0;transform:scale(.96) translateY(8px)}to{opacity:1;transform:scale(1) translateY(0)}}
@media(prefers-reduced-motion:reduce){.modal-backdrop.show,.modal{animation:none}body,.summary-dot,button,input,textarea,tbody tr{transition:none}}
@media(max-width:768px){.page{padding:90px 16px 28px;gap:16px}.summary-sep{display:none}.card{padding:16px}.auth-row{grid-template-columns:1fr}.auth-row button{width:100%}.toolbar{align-items:stretch;flex-direction:column}.search-wrap{max-width:none;flex:none}.actions{justify-content:flex-start}.input-actions{align-items:stretch;flex-direction:column}.input-actions button{width:100%}.modal-backdrop{padding:16px}.modal{border-radius:var(--radius-md)}.modal-header{padding:14px 48px 14px 16px}.modal-body{padding:16px}.modal-actions{padding:12px 16px;flex-direction:column-reverse;align-items:stretch}.modal-actions button{width:100%}.empty-state{padding:16px;align-items:flex-start}}
</style>
</head>
<body>
<main class="page">
  <header class="page-header">
    <h1 class="page-title">API Key 管理器</h1>
    <div class="summary-line">
      <span class="summary-item conn"><span id="summary-dot" class="summary-dot"></span><span id="summary-conn">未连接</span></span>
      <span class="summary-sep">·</span>
      <span class="summary-item" id="summary-desc">管理 CLIProxyAPI 代理服务认证密钥，并为每个密钥维护名称和备注</span>
    </div>
  </header>

  <section class="card">
    <div class="card-header" style="margin-bottom:12px">
      <h2 class="card-title">连接</h2>
    </div>
    <div class="field">
      <label for="management-key">Management Key</label>
      <div class="auth-row"><input id="management-key" type="password" autocomplete="off" placeholder="输入 CLIProxyAPI 的管理密钥"><button id="connect">连接并加载</button></div>
      <small>会自动读取同源官方管理面板已记住的登录状态（兼容 enc::v2:: 与旧版 enc::v1:: 存储），刷新或切回本页时会重新读取；本页不会主动持久化你输入的密钥。</small>
    </div>
    <div id="status" class="status"></div>
  </section>

  <section class="card">
    <div class="card-header">
      <div class="card-title-group">
        <h2 class="card-title">代理 API Key</h2>
        <span id="count" class="count-badge">未连接</span>
      </div>
      <div class="actions">
        <button id="refresh" type="button" class="secondary sm">刷新</button>
        <button id="add" type="button" class="sm">新增 API Key</button>
      </div>
    </div>
    <div class="toolbar">
      <div class="search-wrap">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
        <input id="search" type="search" placeholder="按名称、备注或 API Key 筛选" aria-label="筛选 API Key">
      </div>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th class="col-idx">#</th>
            <th class="col-key">API Key</th>
            <th class="col-name">名称</th>
            <th class="col-remark">备注</th>
            <th class="col-actions">操作</th>
          </tr>
        </thead>
        <tbody id="rows">
          <tr><td colspan="5" class="empty-cell"><div class="empty-state"><span class="empty-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/></svg></span><div><div class="empty-title">请先连接 CLIProxyAPI</div><div class="empty-desc">在上方输入 Management Key 并点击“连接并加载”，或先在管理中心记住登录状态。</div></div></div></td></tr>
        </tbody>
      </table>
    </div>
    <div class="hint">名称和备注只保存到本插件配置中，使用 API Key 的 SHA-256 作为索引；API Key 本身由 CLIProxyAPI 管理 API 持久化。</div>
  </section>
</main>

<div id="modal-backdrop" class="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="modal-title">
  <div class="modal">
    <button type="button" id="modal-close" class="modal-close-floating" aria-label="关闭弹窗">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18"/><path d="m6 6 12 12"/></svg>
    </button>
    <div class="modal-header"><h2 id="modal-title">新增 API Key</h2></div>
    <form id="key-form">
      <div class="modal-body">
        <div class="field">
          <label for="key-value">API Key</label>
          <div class="input-actions">
            <input id="key-value" required autocomplete="off" spellcheck="false" placeholder="例如：sk-...">
            <button type="button" id="generate-key" class="secondary sm">自动生成</button>
          </div>
        </div>
        <div class="field">
          <label for="key-name">名称</label>
          <input id="key-name" maxlength="100" placeholder="例如：个人主账号">
        </div>
        <div class="field">
          <label for="key-remark">备注</label>
          <textarea id="key-remark" maxlength="500" placeholder="例如：用于本地开发"></textarea>
        </div>
      </div>
      <div class="modal-actions">
        <button type="button" id="cancel" class="secondary">取消</button>
        <button type="submit">保存</button>
      </div>
    </form>
  </div>
</div>

<script>
(function(){
  'use strict';
  // 主题同步：读取官方 Management Center 的 cli-proxy-theme（auto/light/white/dark）与同源宿主 data-theme，确保零跳出感。
  const THEME_STORAGE='cli-proxy-theme';
  const systemDark=()=>typeof window.matchMedia==='function'&&window.matchMedia('(prefers-color-scheme: dark)').matches;
  const applyThemeValue=resolved=>{const root=document.documentElement;if(resolved==='dark'){root.setAttribute('data-theme','dark');}else if(resolved==='white'){root.setAttribute('data-theme','white');}else{root.removeAttribute('data-theme');}};
  const resolveThemeFromSetting=theme=>{if(theme==='auto'||!theme)return systemDark()?'dark':'white';if(theme==='dark'||theme==='white'||theme==='light')return theme;return systemDark()?'dark':'white';};
  const readParentTheme=()=>{try{if(window.parent&&window.parent!==window){const attr=window.parent.document.documentElement.getAttribute('data-theme');if(attr==='dark'||attr==='white')return attr;return 'light';}}catch(_){}return '';};
  const readStoredTheme=()=>{try{const raw=window.localStorage&&window.localStorage.getItem(THEME_STORAGE);if(!raw)return '';const trimmed=raw.trim();if(trimmed==='dark'||trimmed==='white'||trimmed==='light'||trimmed==='auto')return resolveThemeFromSetting(trimmed);const parsed=JSON.parse(trimmed);const value=parsed&&parsed.state&&parsed.state.theme;if(typeof value==='string')return resolveThemeFromSetting(value);const resolved=parsed&&parsed.state&&parsed.state.resolvedTheme;if(resolved==='dark'||resolved==='light')return resolved;}catch(_){}return '';};
  const syncTheme=()=>{const fromStorage=readStoredTheme();const fromParent=readParentTheme();applyThemeValue(fromStorage||fromParent||resolveThemeFromSetting('auto'));};
  syncTheme();
  try{if(window.parent&&window.parent!==window&&typeof MutationObserver==='function'){const observer=new MutationObserver(()=>{const attr=readParentTheme();if(attr)applyThemeValue(attr);});observer.observe(window.parent.document.documentElement,{attributes:true,attributeFilter:['data-theme']});}}catch(_){}
  if(typeof window.matchMedia==='function'){const mq=window.matchMedia('(prefers-color-scheme: dark)');const onScheme=()=>{if(!readParentTheme())syncTheme();};if(mq.addEventListener)mq.addEventListener('change',onScheme);}
  window.addEventListener('storage',event=>{if(event&&event.key===THEME_STORAGE)syncTheme();});
  window.addEventListener('focus',syncTheme);
  document.addEventListener('visibilitychange',()=>{if(document.visibilityState==='visible')syncTheme();});

  // 宿主以插件实例 ID（插件文件名去掉扩展名）作为资源与管理路由 ID，因此资源页路径必须按实际实例 ID 匹配；
  // 而名称/备注配置写回稳定的逻辑 ID，避免升级换文件名后丢失已保存的元数据。
  const METADATA_PLUGIN_ID='api-key-manager';
  const pluginInstanceID=()=>{try{const parts=location.pathname.split('/').filter(Boolean);const index=parts.indexOf('plugins');const value=index>=0?parts[index+1]:'';return value&&value!=='dashboard'?value:''}catch(_){return ''}};
  const configPath=id=>'/v0/management/plugins/'+encodeURIComponent(id)+'/config';
  const configCandidates=()=>{const ids=[METADATA_PLUGIN_ID];const instanceID=pluginInstanceID();if(instanceID&&ids.indexOf(instanceID)<0)ids.push(instanceID);return ids.map(configPath);};
  const API_KEYS='/v0/management/api-keys';
  const state={key:'',keys:[],metadata:{},editingIndex:-1,visible:{},connected:false};
  const $=id=>document.getElementById(id);
  const updateSummary=(connText,mode)=>{const dot=$('summary-dot');dot.className='summary-dot'+(mode==='ok'?' on':mode==='error'?' err':'');$('summary-conn').textContent=connText;};
  const status=(message,type)=>{const el=$('status');el.textContent=message||'';el.className='status '+(type||'');if(type==='ok'&&state.connected){updateSummary('已连接','ok');}else if(type==='error'&&!state.connected){updateSummary('连接失败','error');}};
  const AUTH_STORAGE='cli-proxy-auth';
  const ENC_V2_PREFIX='enc::v2::';
  const ENC_V1_PREFIX='enc::v1::';
  const STORAGE_SALT='cli-proxy-api-webui::secure-storage';
  const STORAGE_AREAS=['localStorage','sessionStorage'];
  const KEY_NAMES=[AUTH_STORAGE,'managementKey','management_key','cpa-management-key','cli-proxy-management-key'];
  // 排除解码后残留控制字符或替换字符的乱码，长度不设限以免误伤自定义的短密钥。
  const KEY_PATTERN=/^[^\x00-\x1f\x7f\ufffd]+$/;
  const xorDecode=(body,salt)=>{try{const binary=atob(body);const key=new TextEncoder().encode(salt);const bytes=new Uint8Array(binary.length);for(let index=0;index<binary.length;index++)bytes[index]=binary.charCodeAt(index)^key[index%key.length];return new TextDecoder().decode(bytes)}catch(_){return ''}};
  // 官方面板 v2 只用 host 混淆；v1 还拼接了 navigator.userAgent，浏览器升级后 UA 变化会解不开，必须两种都兼容。
  const officialSalts=()=>{const salts=[STORAGE_SALT+'|'+location.host];try{salts.push(STORAGE_SALT+'|'+location.host+'|'+navigator.userAgent)}catch(_){}salts.push(STORAGE_SALT);return salts;};
  const tryParseJson=text=>{try{return JSON.parse(text)}catch(_){return undefined}};
  // 用错误的混淆密钥也能解出近似可读的乱码，因此必须整串 JSON 解析成功才认。
  const decodeOfficialStorage=raw=>{if(!raw)return '';const prefix=raw.startsWith(ENC_V2_PREFIX)?ENC_V2_PREFIX:raw.startsWith(ENC_V1_PREFIX)?ENC_V1_PREFIX:'';if(!prefix)return raw;const body=raw.slice(prefix.length);for(const salt of officialSalts()){const decoded=xorDecode(body,salt).trim();if(decoded&&tryParseJson(decoded)!==undefined)return decoded}return '';};
  const normalizeKey=value=>{const text=typeof value==='string'?value.trim():'';return text.replace(/^Bearer\s+/i,'').trim();};
  const findStoredKey=value=>{const seen=new Set();const walk=(node,depth)=>{if(!node||typeof node!=='object'||depth>4||seen.has(node))return '';seen.add(node);for(const name of KEY_NAMES){const found=normalizeKey(node[name]);if(found&&KEY_PATTERN.test(found))return found}for(const child of Object.values(node)){const found=walk(child,depth+1);if(found)return found}return ''};return walk(value,0);};
  const keyFromPayload=payload=>{if(!payload)return '';const text=payload.trim();if(text.startsWith('{')){try{return findStoredKey(JSON.parse(text))}catch(_){return ''}}if(text.startsWith('"')){try{const parsed=normalizeKey(JSON.parse(text));return KEY_PATTERN.test(parsed)?parsed:''}catch(_){return ''}}return KEY_PATTERN.test(text)?normalizeKey(text):'';};
  const readStoredKey=()=>{for(const name of KEY_NAMES){for(const area of STORAGE_AREAS){try{const store=window[area];const raw=store&&store.getItem(name);if(!raw)continue;const value=keyFromPayload(decodeOfficialStorage(raw));if(value)return value}catch(_){}}}return '';};
  const request=async(url,options={})=>{if(!state.key)throw new Error('请先输入 Management Key');const headers=new Headers(options.headers||{});headers.set('Authorization','Bearer '+state.key);if(options.body&&!headers.has('Content-Type'))headers.set('Content-Type','application/json');const response=await fetch(url,Object.assign({},options,{headers}));const text=await response.text();let data={};try{data=text?JSON.parse(text):{}}catch(_){data={message:text}}if(!response.ok)throw new Error(data.message||data.error||('请求失败（HTTP '+response.status+'）'));return data;};
  const sha256=async value=>{const bytes=new TextEncoder().encode(value);const digest=await crypto.subtle.digest('SHA-256',bytes);return Array.from(new Uint8Array(digest)).map(item=>item.toString(16).padStart(2,'0')).join('');};
  const copyValue=async value=>{if(navigator.clipboard&&navigator.clipboard.writeText){await navigator.clipboard.writeText(value);return;}const area=document.createElement('textarea');area.value=value;area.style.position='fixed';area.style.opacity='0';document.body.appendChild(area);area.select();try{if(!document.execCommand('copy'))throw new Error('浏览器拒绝复制');}finally{area.remove();}};
  const generateKey=async()=>{try{if(typeof crypto==='undefined'||typeof crypto.getRandomValues!=='function')throw new Error('当前浏览器不支持自动生成 API Key');const bytes=new Uint8Array(32);crypto.getRandomValues(bytes);const value='sk-'+Array.from(bytes,b=>b.toString(16).padStart(2,'0')).join('');$('key-value').value=value;$('key-value').focus();$('key-value').select();try{await copyValue(value);status('已生成 API Key，并已复制到剪切板，请填写名称和备注后保存。','ok');}catch(error){status('已生成 API Key，但复制失败：'+error.message,'error');}}catch(error){status('生成失败：'+error.message,'error')}};
  // 读取时依次尝试稳定 ID 与当前实例 ID，写回固定使用稳定 ID。
  const loadConfig=async()=>{let lastError=null;for(const url of configCandidates()){try{const data=await request(url);return data&&data.api_key_metadata&&typeof data.api_key_metadata==='object'?data.api_key_metadata:{}}catch(error){lastError=error}}throw lastError||new Error('无法读取插件配置');};
  const saveConfig=async metadata=>{await request(configPath(METADATA_PLUGIN_ID),{method:'PATCH',body:JSON.stringify({api_key_metadata:metadata})});state.metadata=metadata;};
  const makeEmptyRow=(title,desc)=>{const row=document.createElement('tr');const cell=document.createElement('td');cell.colSpan=5;cell.className='empty-cell';const box=document.createElement('div');box.className='empty-state';const icon=document.createElement('span');icon.className='empty-icon';icon.setAttribute('aria-hidden','true');const svgNS='http://www.w3.org/2000/svg';const svg=document.createElementNS(svgNS,'svg');svg.setAttribute('viewBox','0 0 24 24');svg.setAttribute('fill','none');svg.setAttribute('stroke','currentColor');svg.setAttribute('stroke-width','1.8');svg.setAttribute('stroke-linecap','round');svg.setAttribute('stroke-linejoin','round');const circle=document.createElementNS(svgNS,'circle');circle.setAttribute('cx','7.5');circle.setAttribute('cy','15.5');circle.setAttribute('r','5.5');const p1=document.createElementNS(svgNS,'path');p1.setAttribute('d','m21 2-9.6 9.6');const p2=document.createElementNS(svgNS,'path');p2.setAttribute('d','m15.5 7.5 3 3L22 7l-3-3');svg.append(circle,p1,p2);icon.appendChild(svg);const body=document.createElement('div');const t=document.createElement('div');t.className='empty-title';t.textContent=title;const d=document.createElement('div');d.className='empty-desc';d.textContent=desc;body.append(t,d);box.append(icon,body);cell.appendChild(box);row.appendChild(cell);return row;};
  const load=async()=>{status('正在加载…');updateSummary('正在连接…','');const [keyData,metadata]=await Promise.all([request(API_KEYS),loadConfig()]);if(!Array.isArray(keyData['api-keys']))throw new Error('宿主返回的 api-keys 不是字符串数组');state.connected=true;state.keys=keyData['api-keys'];state.metadata=metadata;await prepareHashes();render();status('已连接，最后更新：'+new Date().toLocaleTimeString(),'ok');};
  const mask=(value,index)=>state.visible[index]?value:(value.length>8?value.slice(0,4)+'••••'+value.slice(-4):'••••••••');
  const render=()=>{const filter=$('search').value.trim().toLowerCase();const rows=$('rows');rows.textContent='';const items=state.keys.map((key,index)=>({key,index,meta:state.metadata[window.__hashCache[key]||'']||{}})).filter(item=>{const text=(item.key+' '+(item.meta.name||'')+' '+(item.meta.remark||'')).toLowerCase();return !filter||text.includes(filter)});$('count').textContent='共 '+state.keys.length+' 个'+(filter?'，当前显示 '+items.length+' 个':'');if(!items.length){rows.appendChild(state.keys.length?makeEmptyRow('没有匹配项','请尝试更换名称、备注或 API Key 筛选关键字。'):makeEmptyRow('暂无 API Key','点击右上角“新增 API Key”创建第一个代理认证密钥。'));return;}items.forEach(item=>{const row=document.createElement('tr');const idx=document.createElement('td');idx.className='col-idx';idx.textContent='#'+(item.index+1);const keyCell=document.createElement('td');keyCell.className='col-key';const keyWrap=document.createElement('div');keyWrap.className='key-cell';const keyCode=document.createElement('span');keyCode.className='key';keyCode.textContent=mask(item.key,item.index);const toggle=document.createElement('button');toggle.type='button';toggle.className='link';toggle.textContent=state.visible[item.index]?'隐藏':'显示';toggle.onclick=()=>{state.visible[item.index]=!state.visible[item.index];render();};keyWrap.append(keyCode,toggle);keyCell.appendChild(keyWrap);const name=document.createElement('td');name.className='col-name';name.textContent=item.meta.name||'—';const remark=document.createElement('td');remark.className='col-remark';remark.textContent=item.meta.remark||'—';const actions=document.createElement('td');actions.className='col-actions';const actionGroup=document.createElement('div');actionGroup.className='row-actions';const copy=document.createElement('button');copy.type='button';copy.className='ghost';copy.textContent='复制';copy.onclick=()=>copyKey(item.index);const edit=document.createElement('button');edit.type='button';edit.className='ghost';edit.textContent='编辑';edit.onclick=()=>openModal(item.index);const remove=document.createElement('button');remove.type='button';remove.className='ghost delete';remove.textContent='删除';remove.onclick=()=>removeKey(item.index);actionGroup.append(copy,edit,remove);actions.appendChild(actionGroup);row.append(idx,keyCell,name,remark,actions);rows.appendChild(row);});};
  const openModal=index=>{state.editingIndex=index;$('modal-title').textContent=index<0?'新增 API Key':'编辑 API Key';$('key-value').value=index<0?'':state.keys[index];$('generate-key').style.display=index<0?'':'none';$('key-name').value=index<0?'':(state.metadata[window.__hashCache[state.keys[index]]||'']?.name||'');$('key-remark').value=index<0?'':(state.metadata[window.__hashCache[state.keys[index]]||'']?.remark||'');$('modal-backdrop').classList.add('show');$('key-value').focus();};
  const closeModal=()=>{$('modal-backdrop').classList.remove('show');state.editingIndex=-1;};
  const removeKey=async index=>{if(!confirm('确定删除这个 API Key 吗？'))return;try{const oldKey=state.keys[index];const keys=state.keys.filter((_,itemIndex)=>itemIndex!==index);const metadata=Object.assign({},state.metadata);delete metadata[await sha256(oldKey)];await request(API_KEYS,{method:'PUT',body:JSON.stringify(keys)});await saveConfig(metadata);state.keys=keys;render();status('API Key 已删除。','ok');}catch(error){status(error.message,'error');}};
  const copyKey=async index=>{const value=state.keys[index];try{await copyValue(value);status('API Key 已复制。','ok')}catch(error){status('复制失败：'+error.message,'error')}};
  const saveKey=async event=>{event.preventDefault();const value=$('key-value').value.trim();const name=$('key-name').value.trim();const remark=$('key-remark').value.trim();if(!value){status('API Key 不能为空。','error');return;}try{const index=state.editingIndex;const duplicate=state.keys.some((key,itemIndex)=>key===value&&itemIndex!==index);if(duplicate)throw new Error('API Key 已存在。');const keys=state.keys.slice();const metadata=Object.assign({},state.metadata);if(index<0){keys.push(value);metadata[await sha256(value)]={name,remark};}else{const oldKey=keys[index];keys[index]=value;delete metadata[await sha256(oldKey)];metadata[await sha256(value)]={name,remark};}await request(API_KEYS,{method:'PUT',body:JSON.stringify(keys)});await saveConfig(metadata);state.keys=keys;await prepareHashes();closeModal();render();status(index<0?'API Key 已新增。':'API Key 已更新。','ok');}catch(error){status(error.message,'error');}};
  const adoptStoredKey=()=>{const value=readStoredKey();if(!value)return '';state.key=value;$('management-key').value=value;return value;};
  const connect=async()=>{const value=$('management-key').value.trim();if(!value){status('请输入 Management Key。','error');return;}state.key=value;try{await load();}catch(error){state.connected=false;status(error.message,'error');}};
  $('management-key').value=readStoredKey();$('connect').onclick=connect;$('refresh').onclick=async()=>{try{await load();}catch(error){status(error.message,'error');}};$('add').onclick=()=>openModal(-1);$('generate-key').onclick=generateKey;$('cancel').onclick=closeModal;$('modal-close').onclick=closeModal;$('key-form').onsubmit=saveKey;$('search').oninput=render;$('modal-backdrop').onclick=event=>{if(event.target===$('modal-backdrop'))closeModal();};
  document.addEventListener('keydown',event=>{if(event.key==='Escape'&&$('modal-backdrop').classList.contains('show'))closeModal();});
  window.__hashCache={};
  const prepareHashes=async()=>{for(const key of state.keys)window.__hashCache[key]=await sha256(key);};
  state.metadata={};
  // 刷新、切回标签页或官方面板刚写入登录状态时都重新读取，避免仅依赖首屏那一次解析。
  const resyncStoredKey=async()=>{if(state.key)return;if(!adoptStoredKey())return;try{await load();}catch(error){state.connected=false;status('已读取本地登录状态，但连接失败：'+error.message,'error');}};
  window.addEventListener('focus',()=>{void resyncStoredKey();});
  document.addEventListener('visibilitychange',()=>{if(document.visibilityState==='visible')void resyncStoredKey();});
  window.addEventListener('storage',event=>{if(event&&event.key&&KEY_NAMES.indexOf(event.key)>=0)void resyncStoredKey();});
  resyncStoredKey();
})();
</script>
</body>
</html>`
