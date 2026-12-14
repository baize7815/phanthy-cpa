#include <stdint.h>
#include <stdlib.h>

typedef struct { void *ptr; size_t len; } cpa_buffer;
typedef struct {
    uint32_t abi_version;
    void *context;
    int (*call)(void *, const char *, const uint8_t *, size_t, cpa_buffer *);
    void (*free_buffer)(void *, size_t);
} cpa_host;
typedef struct {
    uint32_t abi_version;
    int (*call)(char *, uint8_t *, size_t, cpa_buffer *);
    void (*free_buffer)(void *, size_t);
    void (*shutdown)(void);
} cpa_plugin;

#ifdef _WIN32
#define CPA_EXPORT __declspec(dllexport)
#else
#define CPA_EXPORT
#endif

extern CPA_EXPORT int pluginCall(char *, uint8_t *, size_t, cpa_buffer *);
extern CPA_EXPORT void pluginFree(void *, size_t);
extern CPA_EXPORT void pluginShutdown(void);

static inline void initialize(cpa_plugin *out) {
    out->abi_version = 1;
    out->call = pluginCall;
    out->free_buffer = pluginFree;
    out->shutdown = pluginShutdown;
}

static inline int invoke(cpa_host *host, const char *method,
                         const uint8_t *data, size_t size, cpa_buffer *out) {
    if (!host || !host->call) return -1;
    return host->call(host->context, method, data, size, out);
}

static inline void release(cpa_host *host, cpa_buffer *buffer) {
    if (buffer->ptr && host->free_buffer)
        host->free_buffer(buffer->ptr, buffer->len);
}
