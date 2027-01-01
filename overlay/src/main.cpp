// computer-use-overlay — лёгкий нативный индикатор работы агента на :0.
//
// C++20 + Cairo/Pango + Wayland (zwlr_layer_shell_v1, wl_shm, xdg-output).
// Читает JSON-состояние из CU_OVERLAY_STATE (или /run/user/<uid>/computer-use/
// overlay.json) через inotify и рисует:
//   • плашку «Computer Use — agent is controlling the PC» сверху по центру;
//   • клик-халло (два расходящихся кольца) в точках действий.
//   • рамку фокуса по краю активного монитора, пока агент действует на :0.
//   • постоянную плашку «REC mm:ss · :0» справа сверху, пока идёт запись.
// Все поверхности — OVERLAY layer с пустым input-region (клики проходят насквозь)
// и keyboard_interactivity=none. В idle процесс не рисует и спит в poll().

#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <wayland-client.h>
#include "wlr-layer-shell-unstable-v1-client-protocol.h"
#include "xdg-output-unstable-v1-client-protocol.h"

#include <cairo/cairo.h>
#include <pango/pangocairo.h>
#include <nlohmann/json.hpp>

#include <algorithm>
#include <array>
#include <cerrno>
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <memory>
#include <poll.h>
#include <string>
#include <sys/inotify.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#include <unordered_set>
#include <vector>

namespace {

constexpr const char* kVersion = "0.4.5";
constexpr const char* kBannerText = "Computer Use — agent is controlling the PC";
constexpr const char* kBannerNamespace = "computer-use-overlay";
constexpr const char* kHaloNamespace = "computer-use-overlay-halo";
constexpr const char* kFrameNamespace = "computer-use-overlay-frame";
constexpr const char* kRecNamespace = "computer-use-overlay-rec";
constexpr const char* kRecSampleText = "REC 10:00 · :99";

constexpr int kHaloSize = 96;
constexpr int kHaloHalf = kHaloSize / 2;
constexpr int kBannerPad = 16;   // запас под тень вокруг капсулы
constexpr int kBannerMarginTop = 2;
constexpr int kRecPad = 12;       // запас под тень вокруг REC-плашки
constexpr int kRecPillHeight = 32;
constexpr int kRecRedrawMs = 250;
constexpr double kRecPulsePeriodMs = 1600.0;
constexpr int kFrameMargin = 10;     // отступ тонкой рамки от края монитора
constexpr double kFrameRadius = 24.0;
constexpr int kFrameMs = 16;     // ~60 fps во время анимации
constexpr int kFrameBand = 24;   // толщина полосы, покрывающей кромку и её свечение
constexpr int kFrameCorner = 40; // размер углового фрагмента (скругление + запас под свечение)
constexpr double kFadeMs = 180.0;
constexpr double kHaloDurationMs = 500.0;
constexpr double kHaloSecondDelayMs = 110.0;
constexpr double kPulsePeriodMs = 1400.0;
constexpr double kFrameFadeInMs = 240.0;
constexpr double kFrameFadeOutMs = 360.0;
constexpr double kFramePulsePeriodMs = 4200.0;
constexpr double kFrameBoostMs = 260.0;

volatile sig_atomic_t g_running = 1;

void onSignal(int) { g_running = 0; }

int64_t wallNowMs() {
    using namespace std::chrono;
    return duration_cast<milliseconds>(system_clock::now().time_since_epoch()).count();
}

int64_t steadyNowMs() {
    using namespace std::chrono;
    return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

double clamp01(double v) { return std::clamp(v, 0.0, 1.0); }
double easeOutCubic(double p) {
    p = clamp01(p);
    const double inv = 1.0 - p;
    return 1.0 - inv * inv * inv;
}

std::string defaultStatePath() {
    if (const char* p = std::getenv("CU_OVERLAY_STATE"); p && *p) return p;
    const std::string run = "/run/user/" + std::to_string(getuid());
    struct stat st {};
    if (::stat(run.c_str(), &st) == 0 && S_ISDIR(st.st_mode)) {
        return run + "/computer-use/overlay.json";
    }
    if (const char* xdg = std::getenv("XDG_RUNTIME_DIR"); xdg && *xdg) {
        return std::string(xdg) + "/computer-use/overlay.json";
    }
    return "/tmp/computer-use-" + std::to_string(getuid()) + "/overlay.json";
}

std::string defaultRecordingPath(const std::string& state_path) {
    if (const char* p = std::getenv("CU_OVERLAY_RECORDING"); p && *p) return p;
    std::filesystem::path p(state_path);
    return (p.parent_path() / "recording.json").string();
}

struct ActionState {
    std::string id;
    std::string kind;
    std::string monitor;
    int x = 0;
    int y = 0;
    int64_t at_ms = 0;
    int duration_ms = 500;
};

struct OverlayState {
    int version = 1;
    int64_t seq = 0;
    int64_t active_until_ms = 0;
    std::string monitor;
    std::vector<ActionState> actions;
};

struct RecordingIndicator {
    bool active = false;
    std::string id;
    std::string screen;
    int64_t started_at_ms = 0;
    std::string path;
};

// Чтение state-файла. Отсутствующий файл — валидное пустое состояние.
// Битый/недописанный JSON не меняет последнее известное состояние (false).
bool readStateFile(const std::string& path, OverlayState& out) {
    out = OverlayState{};
    std::ifstream f(path);
    if (!f.good()) return true;
    std::string data((std::istreambuf_iterator<char>(f)), std::istreambuf_iterator<char>());
    if (data.empty()) return true;
    try {
        const auto j = nlohmann::json::parse(data);
        if (!j.is_object()) return false;
        auto getInt = [&](const char* key, int64_t def) -> int64_t {
            auto it = j.find(key);
            if (it != j.end() && it->is_number_integer()) {
                if (it->is_number_unsigned()) return static_cast<int64_t>(it->get<uint64_t>());
                return it->get<int64_t>();
            }
            return def;
        };
        auto getStr = [&](const char* key) -> std::string {
            auto it = j.find(key);
            if (it != j.end() && it->is_string()) return it->get<std::string>();
            return {};
        };
        out.version = static_cast<int>(getInt("version", 1));
        out.seq = getInt("seq", 0);
        out.active_until_ms = getInt("active_until_ms", 0);
        out.monitor = getStr("monitor");
        auto ait = j.find("actions");
        if (ait != j.end() && ait->is_array()) {
            for (const auto& ja : *ait) {
                if (!ja.is_object()) continue;
                ActionState a;
                auto s = [&](const char* key) -> std::string {
                    auto it = ja.find(key);
                    return (it != ja.end() && it->is_string()) ? it->get<std::string>() : std::string{};
                };
                auto n = [&](const char* key, int64_t def) -> int64_t {
                    auto it = ja.find(key);
                    if (it != ja.end() && it->is_number_integer()) {
                        if (it->is_number_unsigned()) return static_cast<int64_t>(it->get<uint64_t>());
                        return it->get<int64_t>();
                    }
                    return def;
                };
                a.id = s("id");
                a.kind = s("kind");
                a.monitor = s("monitor");
                a.x = static_cast<int>(n("x", 0));
                a.y = static_cast<int>(n("y", 0));
                a.at_ms = n("at_ms", 0);
                a.duration_ms = static_cast<int>(n("duration_ms", 500));
                out.actions.push_back(std::move(a));
            }
        }
        return true;
    } catch (const std::exception&) {
        return false;
    }
}

// Индикатор записи (recording.json). Нет файла/пустой — неактивен; битый JSON
// не меняет последнее известное состояние.
bool readRecordingFile(const std::string& path, RecordingIndicator& out) {
    out = RecordingIndicator{};
    std::ifstream f(path);
    if (!f.good()) return true;
    std::string data((std::istreambuf_iterator<char>(f)), std::istreambuf_iterator<char>());
    if (data.empty()) return true;
    try {
        const auto j = nlohmann::json::parse(data);
        if (!j.is_object()) return false;
        auto it = j.find("active");
        out.active = (it != j.end() && it->is_boolean()) ? it->get<bool>() : false;
        auto getStr = [&](const char* key) -> std::string {
            auto v = j.find(key);
            if (v != j.end() && v->is_string()) return v->get<std::string>();
            return {};
        };
        out.id = getStr("id");
        out.screen = getStr("screen");
        out.path = getStr("path");
        auto st = j.find("started_at_ms");
        if (st != j.end() && st->is_number_integer()) {
            out.started_at_ms = st->is_number_unsigned() ? static_cast<int64_t>(st->get<uint64_t>())
                                                         : st->get<int64_t>();
        }
        return true;
    } catch (const std::exception&) {
        return false;
    }
}

struct PillMetrics {
    double pill_w = 0;
    double pill_h = 38;
    int surf_w = 0;
    int surf_h = 0;
    double text_w = 0;
    double text_h = 0;
};

PangoLayout* makeTextLayout(cairo_t* cr, const char* text, double px) {
    PangoLayout* layout = pango_cairo_create_layout(cr);
    PangoFontDescription* desc = pango_font_description_new();
    pango_font_description_set_family(desc, "Geist");
    pango_font_description_set_weight(desc, PANGO_WEIGHT_SEMIBOLD);
    pango_font_description_set_absolute_size(desc, px * PANGO_SCALE);
    pango_layout_set_font_description(layout, desc);
    pango_font_description_free(desc);
    pango_layout_set_text(layout, text, -1);
    return layout;
}

PillMetrics computePillMetrics() {
    PillMetrics pm;
    cairo_surface_t* cs = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, 8, 8);
    cairo_t* cr = cairo_create(cs);
    PangoLayout* layout = makeTextLayout(cr, kBannerText, 13.5);
    int tw = 0, th = 0;
    pango_layout_get_pixel_size(layout, &tw, &th);
    g_object_unref(layout);
    cairo_destroy(cr);
    cairo_surface_destroy(cs);

    constexpr double padL = 16.0, dot = 8.0, gap = 10.0, padR = 18.0;
    pm.text_w = tw;
    pm.text_h = th;
    pm.pill_h = 38.0;
    pm.pill_w = std::ceil(padL + dot + gap + tw + padR);
    pm.surf_w = static_cast<int>(pm.pill_w) + 2 * kBannerPad;
    pm.surf_h = static_cast<int>(pm.pill_h) + 2 * kBannerPad;
    return pm;
}

struct RecPillMetrics {
    double pill_w = 0;
    double pill_h = kRecPillHeight;
    int surf_w = 0;
    int surf_h = 0;
    double text_w = 0;
    double text_h = 0;
};

RecPillMetrics computeRecPillMetrics() {
    RecPillMetrics rm;
    cairo_surface_t* cs = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, 8, 8);
    cairo_t* cr = cairo_create(cs);
    PangoLayout* layout = makeTextLayout(cr, kRecSampleText, 12.5);
    int tw = 0, th = 0;
    pango_layout_get_pixel_size(layout, &tw, &th);
    g_object_unref(layout);
    cairo_destroy(cr);
    cairo_surface_destroy(cs);

    constexpr double padL = 12.0, dot = 7.0, gap = 8.0, padR = 13.0;
    rm.text_w = tw;
    rm.text_h = th;
    rm.pill_h = kRecPillHeight;
    rm.pill_w = std::ceil(padL + dot + gap + tw + padR);
    rm.surf_w = static_cast<int>(rm.pill_w) + 2 * kRecPad;
    rm.surf_h = static_cast<int>(rm.pill_h) + 2 * kRecPad;
    return rm;
}

void roundedRect(cairo_t* cr, double x, double y, double w, double h, double r) {
    r = std::min({r, w / 2.0, h / 2.0});
    cairo_new_sub_path(cr);
    cairo_arc(cr, x + w - r, y + r, r, -M_PI / 2.0, 0.0);
    cairo_arc(cr, x + w - r, y + h - r, r, 0.0, M_PI / 2.0);
    cairo_arc(cr, x + r, y + h - r, r, M_PI / 2.0, M_PI);
    cairo_arc(cr, x + r, y + r, r, M_PI, 3.0 * M_PI / 2.0);
    cairo_close_path(cr);
}

void actionColor(const std::string& kind, double& r, double& g, double& b) {
    if (kind == "drag") {
        r = 0.788; g = 0.780; b = 1.0; // #C9C7FF
    } else if (kind == "scroll") {
        r = 0.580; g = 0.890; b = 0.835; // #94E2D5
    } else {
        r = 0.541; g = 0.706; b = 0.973; // #8AB4F8
    }
}

// --- Wayland объекты -------------------------------------------------------

struct App;

struct Output {
    App* app = nullptr;
    uint32_t global_name = 0;
    wl_output* wl = nullptr;
    zxdg_output_v1* xdg = nullptr;
    std::string name;
    int mode_w = 0, mode_h = 0;
    int scale = 1;
    int logical_x = 0, logical_y = 0;
    int logical_w = 0, logical_h = 0;
    bool have_logical = false;

    int logicalWidth() const {
        if (have_logical && logical_w > 0) return logical_w;
        if (mode_w > 0) return mode_w / std::max(scale, 1);
        return 0;
    }
    int logicalHeight() const {
        if (have_logical && logical_h > 0) return logical_h;
        if (mode_h > 0) return mode_h / std::max(scale, 1);
        return 0;
    }
};

struct ShmBuffer {
    wl_buffer* buffer = nullptr;
    void* data = nullptr;
    size_t size = 0;
    int width = 0;
    int height = 0;
    bool busy = false;
};

struct FramePiece {
    wl_surface* surface = nullptr;
    zwlr_layer_surface_v1* layer = nullptr;
    bool configured = false;
    int width = 0;
    int height = 0;
    int gx = 0;
    int gy = 0;
    uint32_t anchor = 0;
    int margin_top = 0;
    int margin_right = 0;
    int margin_bottom = 0;
    int margin_left = 0;
    ShmBuffer buffer;
};

struct MonitorFrame {
    App* app = nullptr;
    Output* output = nullptr;
    int monitor_width = 0;
    int monitor_height = 0;
    std::array<FramePiece, 8> pieces;
    std::vector<uint8_t> art; // заранее отрисованная рамка в полном разрешении
    wl_callback* frame_cb = nullptr;
    bool frame_ready = true;
    int64_t last_draw_steady = -1000000;
    int64_t fade_start_steady = 0;
    int64_t active_until_wall = 0;
    int64_t last_seq = -1;
    int64_t activity_steady = 0;
};

struct BannerSurface {
    App* app = nullptr;
    Output* output = nullptr;
    wl_surface* surface = nullptr;
    zwlr_layer_surface_v1* layer = nullptr;
    bool configured = false;
    int width = 0;
    int height = 0;
    int64_t last_draw_steady = -1000000;
    int64_t fade_start_steady = 0;
    int64_t active_until_wall = 0;
    ShmBuffer buffer;
};

struct RecSurface {
    App* app = nullptr;
    Output* output = nullptr;
    wl_surface* surface = nullptr;
    zwlr_layer_surface_v1* layer = nullptr;
    bool configured = false;
    int width = 0;
    int height = 0;
    ShmBuffer buffer;
};

struct HaloSurface {
    App* app = nullptr;
    Output* output = nullptr;
    std::string id;
    std::string kind;
    wl_surface* surface = nullptr;
    zwlr_layer_surface_v1* layer = nullptr;
    bool configured = false;
    int width = kHaloSize;
    int height = kHaloSize;
    double cx = kHaloHalf;
    double cy = kHaloHalf;
    int64_t start_steady = 0;
    int64_t duration_ms = 500;
    int64_t last_draw_steady = -1000000;
    ShmBuffer buffer;
};

struct App {
    wl_display* display = nullptr;
    wl_registry* registry = nullptr;
    wl_compositor* compositor = nullptr;
    wl_shm* shm = nullptr;
    zwlr_layer_shell_v1* layer_shell = nullptr;
    zxdg_output_manager_v1* xdg_manager = nullptr;

    std::vector<std::unique_ptr<Output>> outputs;
    std::string state_path;
    std::string state_dir;
    std::string state_base;
    std::string recording_path;
    std::string recording_dir;
    std::string recording_base;
    int inotify_fd = -1;
    int inotify_wd = -1;
    int inotify_wd_rec = -1;

    OverlayState state;
    RecordingIndicator recording;
    std::unordered_set<std::string> seen_actions;
    std::unique_ptr<BannerSurface> banner;
    int64_t closed_banner_until = -1;
    std::unique_ptr<RecSurface> rec;
    int64_t rec_retry_after_wall = 0;
    int64_t rec_last_draw_wall = 0;
    std::unique_ptr<MonitorFrame> frame;
    std::vector<std::unique_ptr<HaloSurface>> halos;
    PillMetrics pill;
    RecPillMetrics rec_pill;

    ~App() { teardown(); }

    bool connectWayland(std::string& err);
    void registryGlobal(uint32_t name, const char* iface, uint32_t version);
    void registryRemove(uint32_t name);
    void initOutputXdg(Output* o);

    Output* findOutput(const std::string& name);
    Output* fallbackOutput();
    Output* chooseBannerOutput();

    bool setupInotify(std::string& err);
    void drainInotify();
    void loadState();
    void applyState();
    void loadRecording();
    void applyRecording();
    void spawnHalo(Output* out, const ActionState& a, int64_t start_steady, int64_t duration_ms);

    void createBanner(Output* out, int64_t steady);
    void destroyBanner(bool closed);
    void onBannerClosed(BannerSurface* b);
    void createRec(Output* out);
    void destroyRec(bool closed);
    void onRecClosed(RecSurface* r);
    void createFrame(Output* out, int64_t steady, int64_t active_until);
    void destroyFrame();
    void drawFrame(MonitorFrame& f, int64_t steady, int64_t wall);
    void destroyHalo(HaloSurface* h);
    void destroyHalosForOutput(Output* out);

    bool ensureBuffer(ShmBuffer& buf, int w, int h);
    void destroyBuffer(ShmBuffer& buf);
    void drawBanner(BannerSurface& b, int64_t steady, int64_t wall);
    void drawRec(RecSurface& r, int64_t wall);
    void drawHalo(HaloSurface& h, int64_t elapsed);
    void tick();
    int nextTimeoutMs() const;
    void teardown();
};

// --- Output / xdg-output listeners ----------------------------------------

void onOutputGeometry(void* data, wl_output*, int32_t, int32_t, int32_t, int32_t,
                      int32_t, const char*, const char*, int32_t) {
    (void)data;
}

void onOutputMode(void* data, wl_output*, uint32_t flags, int32_t width, int32_t height, int32_t) {
    auto* o = static_cast<Output*>(data);
    if ((flags & WL_OUTPUT_MODE_CURRENT) && width > 0 && height > 0) {
        o->mode_w = width;
        o->mode_h = height;
    }
}

void onOutputDone(void*, wl_output*) {}
void onOutputScale(void* data, wl_output*, int32_t factor) {
    auto* o = static_cast<Output*>(data);
    if (factor > 0) o->scale = factor;
}

const wl_output_listener kOutputListener = {
    onOutputGeometry, onOutputMode, onOutputDone, onOutputScale, nullptr, nullptr,
};

void onXdgLogicalPosition(void* data, zxdg_output_v1*, int32_t x, int32_t y) {
    auto* o = static_cast<Output*>(data);
    o->logical_x = x;
    o->logical_y = y;
}

void onXdgLogicalSize(void* data, zxdg_output_v1*, int32_t w, int32_t h) {
    auto* o = static_cast<Output*>(data);
    if (w > 0 && h > 0) {
        o->logical_w = w;
        o->logical_h = h;
        o->have_logical = true;
    }
}

void onXdgDone(void*, zxdg_output_v1*) {}
void onXdgName(void* data, zxdg_output_v1*, const char* name) {
    auto* o = static_cast<Output*>(data);
    if (name) o->name = name;
}
void onXdgDescription(void*, zxdg_output_v1*, const char*) {}

const zxdg_output_v1_listener kXdgOutputListener = {
    onXdgLogicalPosition, onXdgLogicalSize, onXdgDone, onXdgName, onXdgDescription,
};

// --- Registry listener -----------------------------------------------------

void onRegistryGlobal(void* data, wl_registry* registry, uint32_t name,
                      const char* iface, uint32_t version) {
    (void)registry;
    static_cast<App*>(data)->registryGlobal(name, iface, version);
}
void onRegistryGlobalRemove(void* data, wl_registry*, uint32_t name) {
    static_cast<App*>(data)->registryRemove(name);
}
const wl_registry_listener kRegistryListener = {onRegistryGlobal, onRegistryGlobalRemove};

// --- buffer release --------------------------------------------------------

void onBufferRelease(void* data, wl_buffer*) {
    static_cast<ShmBuffer*>(data)->busy = false;
}
const wl_buffer_listener kBufferListener = {onBufferRelease};

// --- layer surface listeners ----------------------------------------------

void onBannerConfigure(void* data, zwlr_layer_surface_v1* layer, uint32_t serial,
                       uint32_t width, uint32_t height) {
    auto* b = static_cast<BannerSurface*>(data);
    zwlr_layer_surface_v1_ack_configure(layer, serial);
    if (width > 0) b->width = static_cast<int>(width);
    if (height > 0) b->height = static_cast<int>(height);
    b->configured = true;
}
void onBannerClosed(void* data, zwlr_layer_surface_v1*) {
    auto* b = static_cast<BannerSurface*>(data);
    if (b->app) b->app->onBannerClosed(b);
}
const zwlr_layer_surface_v1_listener kBannerLayerListener = {onBannerConfigure, onBannerClosed};

void onRecConfigure(void* data, zwlr_layer_surface_v1* layer, uint32_t serial,
                    uint32_t width, uint32_t height) {
    auto* r = static_cast<RecSurface*>(data);
    zwlr_layer_surface_v1_ack_configure(layer, serial);
    if (width > 0) r->width = static_cast<int>(width);
    if (height > 0) r->height = static_cast<int>(height);
    r->configured = true;
}
void onRecClosed(void* data, zwlr_layer_surface_v1*) {
    auto* r = static_cast<RecSurface*>(data);
    if (r->app) r->app->onRecClosed(r);
}
const zwlr_layer_surface_v1_listener kRecLayerListener = {onRecConfigure, onRecClosed};

void onHaloConfigure(void* data, zwlr_layer_surface_v1* layer, uint32_t serial,
                     uint32_t width, uint32_t height) {
    auto* h = static_cast<HaloSurface*>(data);
    zwlr_layer_surface_v1_ack_configure(layer, serial);
    if (width > 0) h->width = static_cast<int>(width);
    if (height > 0) h->height = static_cast<int>(height);
    h->configured = true;
}
void onHaloClosed(void* data, zwlr_layer_surface_v1*) {
    auto* h = static_cast<HaloSurface*>(data);
    if (h->app) h->app->destroyHalo(h);
}
const zwlr_layer_surface_v1_listener kHaloLayerListener = {onHaloConfigure, onHaloClosed};

void onFrameConfigure(void* data, zwlr_layer_surface_v1* layer, uint32_t serial,
                      uint32_t width, uint32_t height) {
    zwlr_layer_surface_v1_ack_configure(layer, serial);
    auto* p = static_cast<FramePiece*>(data);
    if (!p) return;
    if (width > 0) p->width = static_cast<int>(width);
    if (height > 0) p->height = static_cast<int>(height);
    p->configured = true;
}

void onFrameClosed(void* data, zwlr_layer_surface_v1*) {
    if (auto* p = static_cast<FramePiece*>(data)) p->configured = false;
}

const zwlr_layer_surface_v1_listener kFrameLayerListener = {onFrameConfigure, onFrameClosed};

void onFramePulse(void* data, wl_callback* cb, uint32_t) {
    auto* f = static_cast<MonitorFrame*>(data);
    if (f && f->frame_cb == cb) f->frame_cb = nullptr;
    wl_callback_destroy(cb);
    if (f) f->frame_ready = true;
}

const wl_callback_listener kFramePulseListener = {onFramePulse};

// --- App methods -----------------------------------------------------------

void App::initOutputXdg(Output* o) {
    if (!xdg_manager || !o || !o->wl || o->xdg) return;
    o->xdg = zxdg_output_manager_v1_get_xdg_output(xdg_manager, o->wl);
    if (o->xdg) zxdg_output_v1_add_listener(o->xdg, &kXdgOutputListener, o);
}

void App::registryGlobal(uint32_t name, const char* iface, uint32_t version) {
    if (!iface) return;
    if (std::strcmp(iface, wl_compositor_interface.name) == 0) {
        compositor = static_cast<wl_compositor*>(wl_registry_bind(
            registry, name, &wl_compositor_interface, std::min<uint32_t>(version, 4)));
    } else if (std::strcmp(iface, wl_shm_interface.name) == 0) {
        shm = static_cast<wl_shm*>(wl_registry_bind(registry, name, &wl_shm_interface, 1));
    } else if (std::strcmp(iface, zwlr_layer_shell_v1_interface.name) == 0) {
        layer_shell = static_cast<zwlr_layer_shell_v1*>(wl_registry_bind(
            registry, name, &zwlr_layer_shell_v1_interface, std::min<uint32_t>(version, 4)));
    } else if (std::strcmp(iface, zxdg_output_manager_v1_interface.name) == 0) {
        xdg_manager = static_cast<zxdg_output_manager_v1*>(wl_registry_bind(
            registry, name, &zxdg_output_manager_v1_interface, std::min<uint32_t>(version, 2)));
        for (auto& o : outputs) initOutputXdg(o.get());
    } else if (std::strcmp(iface, wl_output_interface.name) == 0) {
        auto o = std::make_unique<Output>();
        o->app = this;
        o->global_name = name;
        o->wl = static_cast<wl_output*>(wl_registry_bind(
            registry, name, &wl_output_interface, std::min<uint32_t>(version, 3)));
        if (o->wl) {
            wl_output_add_listener(o->wl, &kOutputListener, o.get());
            Output* raw = o.get();
            outputs.push_back(std::move(o));
            initOutputXdg(raw);
        }
    }
}

void App::registryRemove(uint32_t name) {
    for (auto it = outputs.begin(); it != outputs.end(); ++it) {
        Output* o = it->get();
        if (o->global_name != name) continue;
        destroyHalosForOutput(o);
        if (frame && frame->output == o) destroyFrame();
        if (banner && banner->output == o) destroyBanner(false);
        if (rec && rec->output == o) destroyRec(false);
        if (o->xdg) { zxdg_output_v1_destroy(o->xdg); o->xdg = nullptr; }
        if (o->wl) { wl_output_destroy(o->wl); o->wl = nullptr; }
        outputs.erase(it);
        return;
    }
}

Output* App::findOutput(const std::string& name) {
    for (auto& o : outputs) {
        if (o->wl && !o->name.empty() && o->name == name &&
            o->logicalWidth() > 0 && o->logicalHeight() > 0) {
            return o.get();
        }
    }
    return nullptr;
}

Output* App::fallbackOutput() {
    for (auto& o : outputs) {
        if (o->wl && o->logicalWidth() > 0 && o->logicalHeight() > 0) return o.get();
    }
    for (auto& o : outputs) {
        if (o->wl) return o.get();
    }
    return nullptr;
}

Output* App::chooseBannerOutput() {
    if (!state.monitor.empty()) {
        if (Output* o = findOutput(state.monitor)) return o;
    }
    return fallbackOutput();
}

bool App::connectWayland(std::string& err) {
    display = wl_display_connect(nullptr);
    if (!display) {
        const char* wd = std::getenv("WAYLAND_DISPLAY");
        const char* xdg = std::getenv("XDG_RUNTIME_DIR");
        err = "не удалось подключиться к Wayland (WAYLAND_DISPLAY=" +
              std::string(wd ? wd : "") + ", XDG_RUNTIME_DIR=" + std::string(xdg ? xdg : "") +
              "). Запускай с окружением пользовательской Wayland-сессии (:0).";
        return false;
    }
    registry = wl_display_get_registry(display);
    if (!registry) {
        err = "wl_display_get_registry завершился ошибкой";
        return false;
    }
    wl_registry_add_listener(registry, &kRegistryListener, this);
    if (wl_display_roundtrip(display) < 0) {
        err = "ошибка Wayland при получении списка глобальных объектов";
        return false;
    }
    if (!compositor || !shm || !layer_shell) {
        err = "композитор не поддерживает wlr-layer-shell / wl_compositor / wl_shm (нужен Hyprland)";
        return false;
    }
    if (wl_display_roundtrip(display) < 0) {
        err = "ошибка Wayland при получении информации о мониторах";
        return false;
    }
    return true;
}

bool App::setupInotify(std::string& err) {
    state_path = defaultStatePath();
    const std::filesystem::path p(state_path);
    state_dir = p.parent_path().empty() ? "." : p.parent_path().string();
    state_base = p.filename().string();
    recording_path = defaultRecordingPath(state_path);
    const std::filesystem::path rp(recording_path);
    recording_dir = rp.parent_path().empty() ? "." : rp.parent_path().string();
    recording_base = rp.filename().string();
    std::error_code ec;
    std::filesystem::create_directories(state_dir, ec);
    if (ec) {
        err = "не удалось создать каталог состояния " + state_dir + ": " + ec.message();
        return false;
    }
    if (recording_dir != state_dir) {
        std::filesystem::create_directories(recording_dir, ec);
        if (ec) {
            err = "не удалось создать каталог состояния " + recording_dir + ": " + ec.message();
            return false;
        }
    }
    inotify_fd = ::inotify_init1(IN_CLOEXEC | IN_NONBLOCK);
    if (inotify_fd < 0) {
        err = "inotify_init1: " + std::string(std::strerror(errno));
        return false;
    }
    inotify_wd = ::inotify_add_watch(
        inotify_fd, state_dir.c_str(),
        IN_CLOSE_WRITE | IN_MOVED_TO | IN_CREATE | IN_DELETE |
            IN_MOVE_SELF | IN_DELETE_SELF | IN_Q_OVERFLOW);
    if (inotify_wd < 0) {
        err = "inotify_add_watch(" + state_dir + "): " + std::string(std::strerror(errno));
        return false;
    }
    inotify_wd_rec = inotify_wd;
    if (recording_dir != state_dir) {
        inotify_wd_rec = ::inotify_add_watch(
            inotify_fd, recording_dir.c_str(),
            IN_CLOSE_WRITE | IN_MOVED_TO | IN_CREATE | IN_DELETE |
                IN_MOVE_SELF | IN_DELETE_SELF | IN_Q_OVERFLOW);
        if (inotify_wd_rec < 0) {
            err = "inotify_add_watch(" + recording_dir + "): " + std::string(std::strerror(errno));
            return false;
        }
    }
    return true;
}

void App::drainInotify() {
    alignas(inotify_event) char buf[8192];
    const bool same_dir = recording_dir == state_dir;
    auto add_watch = [&](const std::string& dir) {
        return ::inotify_add_watch(
            inotify_fd, dir.c_str(),
            IN_CLOSE_WRITE | IN_MOVED_TO | IN_CREATE | IN_DELETE |
                IN_MOVE_SELF | IN_DELETE_SELF | IN_Q_OVERFLOW);
    };
    for (;;) {
        ssize_t len = ::read(inotify_fd, buf, sizeof(buf));
        if (len < 0) {
            if (errno == EINTR) continue;
            break;
        }
        if (len == 0) break;
        for (char* ptr = buf; ptr < buf + len;) {
            auto* ev = reinterpret_cast<inotify_event*>(ptr);
            bool state_changed = false;
            bool recording_changed = false;
            if (ev->len > 0) {
                const std::string nm(ev->name, ::strnlen(ev->name, ev->len));
                if (nm == state_base) state_changed = true;
                if (nm == recording_base) recording_changed = true;
            }
            if (ev->mask & (IN_Q_OVERFLOW | IN_MOVE_SELF | IN_DELETE_SELF)) {
                state_changed = true;
                recording_changed = true;
            }
            if (state_changed) loadState();
            if (recording_changed) loadRecording();
            if (ev->mask & IN_IGNORED) {
                if (ev->wd == inotify_wd) {
                    inotify_wd = add_watch(state_dir);
                    if (same_dir) inotify_wd_rec = inotify_wd;
                }
                if (!same_dir && ev->wd == inotify_wd_rec) {
                    inotify_wd_rec = add_watch(recording_dir);
                }
            }
            ptr += sizeof(inotify_event) + ev->len;
        }
    }
}

bool App::ensureBuffer(ShmBuffer& b, int w, int h) {
    if (w <= 0 || h <= 0) return false;
    if (b.buffer && b.width == w && b.height == h) return true;
    if (b.busy) return false;
    destroyBuffer(b);
    if (!shm) return false;
    const size_t stride = static_cast<size_t>(w) * 4;
    const size_t size = stride * static_cast<size_t>(h);
    int fd = ::memfd_create("computer-use-overlay", MFD_CLOEXEC);
    if (fd < 0) return false;
    if (::ftruncate(fd, static_cast<off_t>(size)) < 0) {
        ::close(fd);
        return false;
    }
    wl_shm_pool* pool = wl_shm_create_pool(shm, fd, static_cast<int32_t>(size));
    if (!pool) {
        ::close(fd);
        return false;
    }
    void* data = ::mmap(nullptr, size, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    ::close(fd);
    if (data == MAP_FAILED) {
        wl_shm_pool_destroy(pool);
        return false;
    }
    wl_buffer* wb = wl_shm_pool_create_buffer(pool, 0, w, h, static_cast<int32_t>(stride),
                                              WL_SHM_FORMAT_ARGB8888);
    wl_shm_pool_destroy(pool);
    if (!wb) {
        ::munmap(data, size);
        return false;
    }
    b.buffer = wb;
    b.data = data;
    b.size = size;
    b.width = w;
    b.height = h;
    b.busy = false;
    wl_buffer_add_listener(b.buffer, &kBufferListener, &b);
    return true;
}

void App::destroyBuffer(ShmBuffer& b) {
    if (b.buffer) {
        wl_buffer_destroy(b.buffer);
    }
    if (b.data && b.size) ::munmap(b.data, b.size);
    b = ShmBuffer{};
}

void App::spawnHalo(Output* out, const ActionState& a, int64_t start_steady, int64_t duration_ms) {
    if (!compositor || !layer_shell || !out || !out->wl) return;
    const int out_w = out->logicalWidth();
    const int out_h = out->logicalHeight();
    if (out_w <= 0 || out_h <= 0) return;

    const int x0 = std::clamp(a.x - kHaloHalf, 0, std::max(0, out_w - kHaloSize));
    const int y0 = std::clamp(a.y - kHaloHalf, 0, std::max(0, out_h - kHaloSize));

    auto h = std::make_unique<HaloSurface>();
    h->app = this;
    h->output = out;
    h->id = a.id;
    h->kind = a.kind;
    h->width = kHaloSize;
    h->height = kHaloSize;
    h->cx = static_cast<double>(a.x - x0);
    h->cy = static_cast<double>(a.y - y0);
    h->start_steady = start_steady;
    h->duration_ms = std::max<int64_t>(duration_ms, 50);
    h->surface = wl_compositor_create_surface(compositor);
    if (!h->surface) return;
    if (wl_region* empty = wl_compositor_create_region(compositor)) {
        wl_surface_set_input_region(h->surface, empty);
        wl_region_destroy(empty);
    }
    h->layer = zwlr_layer_shell_v1_get_layer_surface(
        layer_shell, h->surface, out->wl, ZWLR_LAYER_SHELL_V1_LAYER_OVERLAY, kHaloNamespace);
    if (!h->layer) {
        wl_surface_destroy(h->surface);
        return;
    }
    zwlr_layer_surface_v1_set_size(h->layer, kHaloSize, kHaloSize);
    zwlr_layer_surface_v1_set_anchor(
        h->layer, ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP | ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT);
    // -1: не сдвигаться ниже exclusive-зон (топ-бара), координаты халло точные.
    zwlr_layer_surface_v1_set_exclusive_zone(h->layer, -1);
    zwlr_layer_surface_v1_set_keyboard_interactivity(
        h->layer, ZWLR_LAYER_SURFACE_V1_KEYBOARD_INTERACTIVITY_NONE);
    zwlr_layer_surface_v1_set_margin(h->layer, y0, 0, 0, x0);
    zwlr_layer_surface_v1_add_listener(h->layer, &kHaloLayerListener, h.get());
    wl_surface_commit(h->surface);
    halos.push_back(std::move(h));
}

void App::createBanner(Output* out, int64_t steady) {
    if (!compositor || !layer_shell || !out || !out->wl) return;
    auto b = std::make_unique<BannerSurface>();
    b->app = this;
    b->output = out;
    b->width = pill.surf_w;
    b->height = pill.surf_h;
    b->fade_start_steady = steady;
    b->active_until_wall = state.active_until_ms;
    b->surface = wl_compositor_create_surface(compositor);
    if (!b->surface) return;
    if (wl_region* empty = wl_compositor_create_region(compositor)) {
        wl_surface_set_input_region(b->surface, empty);
        wl_region_destroy(empty);
    }
    b->layer = zwlr_layer_shell_v1_get_layer_surface(
        layer_shell, b->surface, out->wl, ZWLR_LAYER_SHELL_V1_LAYER_OVERLAY, kBannerNamespace);
    if (!b->layer) {
        wl_surface_destroy(b->surface);
        return;
    }
    const int out_w = out->logicalWidth();
    const int left = out_w > 0 ? std::max(0, (out_w - pill.surf_w) / 2) : 0;
    zwlr_layer_surface_v1_set_size(b->layer, static_cast<uint32_t>(pill.surf_w),
                                   static_cast<uint32_t>(pill.surf_h));
    zwlr_layer_surface_v1_set_anchor(
        b->layer, ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP | ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT);
    zwlr_layer_surface_v1_set_exclusive_zone(b->layer, 0);
    zwlr_layer_surface_v1_set_keyboard_interactivity(
        b->layer, ZWLR_LAYER_SURFACE_V1_KEYBOARD_INTERACTIVITY_NONE);
    zwlr_layer_surface_v1_set_margin(b->layer, kBannerMarginTop, 0, 0, left);
    zwlr_layer_surface_v1_add_listener(b->layer, &kBannerLayerListener, b.get());
    wl_surface_commit(b->surface);
    banner = std::move(b);
}

void App::destroyBanner(bool closed) {
    if (!banner) return;
    BannerSurface* b = banner.get();
    if (closed) closed_banner_until = b->active_until_wall;
    if (b->layer) { zwlr_layer_surface_v1_destroy(b->layer); b->layer = nullptr; }
    if (b->surface) { wl_surface_destroy(b->surface); b->surface = nullptr; }
    destroyBuffer(b->buffer);
    banner.reset();
}

void App::onBannerClosed(BannerSurface* b) {
    if (banner && banner.get() == b) destroyBanner(true);
}

void App::createRec(Output* out) {
    if (!compositor || !layer_shell || !out || !out->wl) return;
    auto r = std::make_unique<RecSurface>();
    r->app = this;
    r->output = out;
    r->width = rec_pill.surf_w;
    r->height = rec_pill.surf_h;
    r->surface = wl_compositor_create_surface(compositor);
    if (!r->surface) return;
    if (wl_region* empty = wl_compositor_create_region(compositor)) {
        wl_surface_set_input_region(r->surface, empty);
        wl_region_destroy(empty);
    }
    r->layer = zwlr_layer_shell_v1_get_layer_surface(
        layer_shell, r->surface, out->wl, ZWLR_LAYER_SHELL_V1_LAYER_OVERLAY, kRecNamespace);
    if (!r->layer) {
        wl_surface_destroy(r->surface);
        return;
    }
    zwlr_layer_surface_v1_set_size(r->layer, static_cast<uint32_t>(rec_pill.surf_w),
                                   static_cast<uint32_t>(rec_pill.surf_h));
    zwlr_layer_surface_v1_set_anchor(
        r->layer, ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP | ZWLR_LAYER_SURFACE_V1_ANCHOR_RIGHT);
    zwlr_layer_surface_v1_set_exclusive_zone(r->layer, 0);
    zwlr_layer_surface_v1_set_keyboard_interactivity(
        r->layer, ZWLR_LAYER_SURFACE_V1_KEYBOARD_INTERACTIVITY_NONE);
    zwlr_layer_surface_v1_set_margin(r->layer, kBannerMarginTop, 12, 0, 0);
    zwlr_layer_surface_v1_add_listener(r->layer, &kRecLayerListener, r.get());
    wl_surface_commit(r->surface);
    rec = std::move(r);
}

void App::destroyRec(bool closed) {
    if (!rec) return;
    RecSurface* r = rec.get();
    if (closed) rec_retry_after_wall = wallNowMs() + 1000;
    if (r->layer) { zwlr_layer_surface_v1_destroy(r->layer); r->layer = nullptr; }
    if (r->surface) { wl_surface_destroy(r->surface); r->surface = nullptr; }
    destroyBuffer(r->buffer);
    rec.reset();
}

void App::onRecClosed(RecSurface* r) {
    if (rec && rec.get() == r) destroyRec(true);
}

void App::destroyFrame() {
    if (!frame) return;
    if (frame->frame_cb) {
        wl_callback_destroy(frame->frame_cb);
        frame->frame_cb = nullptr;
    }
    for (auto& p : frame->pieces) {
        if (p.layer) { zwlr_layer_surface_v1_destroy(p.layer); p.layer = nullptr; }
        if (p.surface) { wl_surface_destroy(p.surface); p.surface = nullptr; }
        destroyBuffer(p.buffer);
    }
    frame.reset();
}

static std::vector<uint8_t> buildFrameArt(int w, int h);

void App::createFrame(Output* out, int64_t steady, int64_t active_until) {
    if (!compositor || !layer_shell || !out || !out->wl) return;
    const int out_w = out->logicalWidth();
    const int out_h = out->logicalHeight();
    if (out_w <= 2 || out_h <= 2) return;

    auto f = std::make_unique<MonitorFrame>();
    f->app = this;
    f->output = out;
    f->monitor_width = out_w;
    f->monitor_height = out_h;
    f->fade_start_steady = steady;
    f->active_until_wall = active_until;
    f->last_seq = state.seq;
    f->activity_steady = steady;
    f->art = buildFrameArt(out_w, out_h);
    if (f->art.empty()) return;

    if (out_w < 2 * kFrameCorner + 2 || out_h < 2 * kFrameCorner + 2) return;
    const int C = kFrameCorner;
    const int B = kFrameBand;
    const int tw = out_w - 2 * C;
    const int sh = out_h - 2 * C;
    constexpr uint32_t T = ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP;
    constexpr uint32_t R = ZWLR_LAYER_SURFACE_V1_ANCHOR_RIGHT;
    constexpr uint32_t BOT = ZWLR_LAYER_SURFACE_V1_ANCHOR_BOTTOM;
    constexpr uint32_t L = ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT;
    struct Spec { int gx, gy, w, h; int mt, mr, mb, ml; uint32_t anchor; };
    // Восемь небольших поверхностей вместо одной на весь монитор: полный
    // фон 1920×1080 на 60 fps в Cairo съедал почти целое ядро, а для рамки
    // нужна лишь узкая полоса вдоль краёв. Все фрагменты рисуют один и тот
    // же глобальный контур, поэтому стыки остаются бесшовными.
    const std::array<Spec, 8> specs = {{
        {0,       0,       C,  C,  0, 0, 0, 0, T | L},   // top-left
        {C,       0,       tw, B,  0, 0, 0, C, T | L},   // top
        {out_w - C, 0,     C,  C,  0, 0, 0, 0, T | R},   // top-right
        {out_w - B, C,     B,  sh, C, 0, 0, 0, T | R},   // right
        {out_w - C, out_h - C, C, C, 0, 0, 0, 0, BOT | R}, // bottom-right
        {C,       out_h - B, tw, B, 0, 0, 0, C, BOT | L}, // bottom
        {0,       out_h - C, C, C, 0, 0, 0, 0, BOT | L}, // bottom-left
        {0,       C,       B,  sh, C, 0, 0, 0, T | L},   // left
    }};
    auto cleanup = [&]() {
        for (auto& p : f->pieces) {
            if (p.layer) { zwlr_layer_surface_v1_destroy(p.layer); p.layer = nullptr; }
            if (p.surface) { wl_surface_destroy(p.surface); p.surface = nullptr; }
            destroyBuffer(p.buffer);
        }
    };
    for (size_t i = 0; i < specs.size(); ++i) {
        const Spec& s = specs[i];
        FramePiece& p = f->pieces[i];
        p.gx = s.gx; p.gy = s.gy;
        p.width = s.w; p.height = s.h;
        p.anchor = s.anchor;
        p.margin_top = s.mt; p.margin_right = s.mr;
        p.margin_bottom = s.mb; p.margin_left = s.ml;
        p.surface = wl_compositor_create_surface(compositor);
        if (!p.surface) { cleanup(); return; }
        if (wl_region* empty = wl_compositor_create_region(compositor)) {
            wl_surface_set_input_region(p.surface, empty);
            wl_region_destroy(empty);
        }
        p.layer = zwlr_layer_shell_v1_get_layer_surface(
            layer_shell, p.surface, out->wl, ZWLR_LAYER_SHELL_V1_LAYER_OVERLAY, kFrameNamespace);
        if (!p.layer) { cleanup(); return; }
        zwlr_layer_surface_v1_set_size(p.layer, s.w, s.h);
        zwlr_layer_surface_v1_set_anchor(p.layer, s.anchor);
        // -1: игнорировать exclusive-зоны, рамка строго по краям монитора.
        zwlr_layer_surface_v1_set_exclusive_zone(p.layer, -1);
        zwlr_layer_surface_v1_set_keyboard_interactivity(
            p.layer, ZWLR_LAYER_SURFACE_V1_KEYBOARD_INTERACTIVITY_NONE);
        zwlr_layer_surface_v1_set_margin(p.layer, s.mt, s.mr, s.mb, s.ml);
        zwlr_layer_surface_v1_add_listener(p.layer, &kFrameLayerListener, &p);
        wl_surface_commit(p.surface);
    }
    frame = std::move(f);
}

void App::destroyHalo(HaloSurface* target) {
    auto it = std::find_if(halos.begin(), halos.end(),
                           [&](const std::unique_ptr<HaloSurface>& p) { return p.get() == target; });
    if (it == halos.end()) return;
    HaloSurface* h = it->get();
    if (h->layer) { zwlr_layer_surface_v1_destroy(h->layer); h->layer = nullptr; }
    if (h->surface) { wl_surface_destroy(h->surface); h->surface = nullptr; }
    destroyBuffer(h->buffer);
    halos.erase(it);
}

void App::destroyHalosForOutput(Output* out) {
    for (size_t i = 0; i < halos.size();) {
        if (halos[i]->output == out) {
            destroyHalo(halos[i].get());
        } else {
            ++i;
        }
    }
}

void App::loadState() {
    OverlayState ns;
    if (!readStateFile(state_path, ns)) return;
    state = std::move(ns);
    applyState();
}

void App::applyState() {
    const int64_t wall = wallNowMs();
    const int64_t steady = steadyNowMs();

    if (banner) {
        if (state.active_until_ms <= wall) {
            destroyBanner(false);
        } else {
            Output* target = chooseBannerOutput();
            if (!target || target != banner->output) {
                destroyBanner(false);
            } else {
                banner->active_until_wall = state.active_until_ms;
            }
        }
    }

    if (frame) {
        if (state.active_until_ms <= wall) {
            destroyFrame();
        } else {
            Output* target = chooseBannerOutput();
            if (!target || target != frame->output) {
                destroyFrame();
            } else {
                frame->active_until_wall = state.active_until_ms;
                if (state.seq != frame->last_seq) {
                    frame->last_seq = state.seq;
                    frame->activity_steady = steady;
                }
            }
        }
    }

    for (const auto& a : state.actions) {
        if (a.id.empty() || seen_actions.contains(a.id)) continue;
        seen_actions.insert(a.id);
        if (a.monitor.empty()) continue;
        const int64_t dur = a.duration_ms > 0 ? a.duration_ms : static_cast<int64_t>(kHaloDurationMs);
        int64_t age = wall - a.at_ms;
        if (age >= dur) continue;
        if (age < 0) age = 0;
        Output* out = findOutput(a.monitor);
        if (!out) continue;
        spawnHalo(out, a, steady - age, dur);
    }
    if (seen_actions.size() > 512) {
        std::unordered_set<std::string> current;
        for (const auto& a : state.actions) {
            if (!a.id.empty()) current.insert(a.id);
        }
        seen_actions.swap(current);
    }
}

void App::loadRecording() {
    RecordingIndicator nr;
    if (!readRecordingFile(recording_path, nr)) return;
    recording = std::move(nr);
    applyRecording();
}

void App::applyRecording() {
    if (!recording.active && rec) destroyRec(false);
}

void App::drawBanner(BannerSurface& b, int64_t steady, int64_t wall) {
    if (!b.configured || !b.surface) return;
    if (steady - b.last_draw_steady < kFrameMs) return;
    const int w = b.width > 0 ? b.width : pill.surf_w;
    const int h = b.height > 0 ? b.height : pill.surf_h;
    if (w <= 0 || h <= 0) return;
    if (b.buffer.busy) return;
    if (!ensureBuffer(b.buffer, w, h)) return;
    b.last_draw_steady = steady;

    const double elapsed = std::max<double>(0.0, static_cast<double>(steady - b.fade_start_steady));
    const double remaining = static_cast<double>(b.active_until_wall - wall);
    double alpha = 1.0;
    double slide = 0.0;
    if (elapsed < kFadeMs) {
        const double e = easeOutCubic(elapsed / kFadeMs);
        alpha *= e;
        slide = -10.0 * (1.0 - e);
    }
    if (remaining < kFadeMs) {
        const double e = easeOutCubic(clamp01(remaining / kFadeMs));
        alpha *= e;
        slide = -5.0 * (1.0 - e);
    }
    alpha = clamp01(alpha);
    const double pulse = 0.5 + 0.5 * std::sin(2.0 * M_PI * (elapsed / kPulsePeriodMs));

    auto* cs = cairo_image_surface_create_for_data(
        static_cast<unsigned char*>(b.buffer.data), CAIRO_FORMAT_ARGB32, w, h, w * 4);
    cairo_t* cr = cairo_create(cs);
    cairo_set_operator(cr, CAIRO_OPERATOR_SOURCE);
    cairo_set_source_rgba(cr, 0, 0, 0, 0);
    cairo_paint(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);
    cairo_set_antialias(cr, CAIRO_ANTIALIAS_BEST);

    const double pill_w = pill.pill_w;
    const double pill_h = pill.pill_h;
    const double pill_x = std::round((w - pill_w) / 2.0);
    const double pill_y = std::round((h - pill_h) / 2.0 + slide);
    const double radius = pill_h / 2.0;

    // Мягкая тень: несколько расширяющихся скруглённых прямоугольников.
    for (int i = 8; i >= 1; --i) {
        const double grow = static_cast<double>(i);
        roundedRect(cr, pill_x - grow, pill_y - grow + 2.0, pill_w + 2 * grow,
                    pill_h + 2 * grow, radius + grow);
        cairo_set_source_rgba(cr, 0.0, 0.0, 0.0, 0.05 * alpha);
        cairo_fill(cr);
    }

    // Тёмная стеклянная капсула.
    roundedRect(cr, pill_x, pill_y, pill_w, pill_h, radius);
    cairo_pattern_t* grad = cairo_pattern_create_linear(0, pill_y, 0, pill_y + pill_h);
    cairo_pattern_add_color_stop_rgba(grad, 0.0, 0.118, 0.129, 0.176, 0.95 * alpha);
    cairo_pattern_add_color_stop_rgba(grad, 1.0, 0.063, 0.071, 0.106, 0.95 * alpha);
    cairo_set_source(cr, grad);
    cairo_fill(cr);
    cairo_pattern_destroy(grad);

    // Тонкая рамка + верхний блик.
    roundedRect(cr, pill_x + 0.5, pill_y + 0.5, pill_w - 1.0, pill_h - 1.0, radius - 0.5);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.14 * alpha);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);

    // Пульсирующая акцентная точка со свечением.
    const double dot_x = pill_x + 16.0 + 4.0;
    const double dot_y = pill_y + pill_h / 2.0;
    const double dot_r = 3.3 * (0.86 + 0.14 * pulse);
    const double glow_r = 11.0;
    cairo_pattern_t* glow = cairo_pattern_create_radial(dot_x, dot_y, 0, dot_x, dot_y, glow_r);
    cairo_pattern_add_color_stop_rgba(glow, 0.0, 0.541, 0.706, 0.973, (0.30 + 0.30 * pulse) * alpha);
    cairo_pattern_add_color_stop_rgba(glow, 0.45, 0.541, 0.706, 0.973, (0.10 + 0.12 * pulse) * alpha);
    cairo_pattern_add_color_stop_rgba(glow, 1.0, 0.541, 0.706, 0.973, 0.0);
    cairo_set_source(cr, glow);
    cairo_arc(cr, dot_x, dot_y, glow_r, 0, 2.0 * M_PI);
    cairo_fill(cr);
    cairo_pattern_destroy(glow);

    cairo_set_source_rgba(cr, 0.541, 0.706, 0.973, alpha);
    cairo_arc(cr, dot_x, dot_y, dot_r, 0, 2.0 * M_PI);
    cairo_fill(cr);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.55 * alpha);
    cairo_arc(cr, dot_x - 0.8, dot_y - 0.9, dot_r * 0.35, 0, 2.0 * M_PI);
    cairo_fill(cr);

    // Текст.
    PangoLayout* layout = makeTextLayout(cr, kBannerText, 13.5);
    const double text_x = pill_x + 16.0 + 8.0 + 10.0;
    const double text_y = pill_y + (pill_h - pill.text_h) / 2.0;
    cairo_set_source_rgba(cr, 0.953, 0.965, 0.985, 0.96 * alpha);
    cairo_move_to(cr, text_x, text_y);
    pango_cairo_show_layout(cr, layout);
    g_object_unref(layout);

    cairo_destroy(cr);
    cairo_surface_flush(cs);
    cairo_surface_destroy(cs);

    b.buffer.busy = true;
    wl_surface_attach(b.surface, b.buffer.buffer, 0, 0);
    wl_surface_damage(b.surface, 0, 0, w, h);
    wl_surface_commit(b.surface);
}

void App::drawRec(RecSurface& r, int64_t wall) {
    if (!r.configured || !r.surface) return;
    const int w = r.width > 0 ? r.width : rec_pill.surf_w;
    const int h = r.height > 0 ? r.height : rec_pill.surf_h;
    if (w <= 0 || h <= 0) return;
    if (r.buffer.busy) return;
    if (!ensureBuffer(r.buffer, w, h)) return;

    long long started = recording.started_at_ms > 0 ? recording.started_at_ms : wall;
    long long elapsed = std::max<long long>(0, static_cast<long long>(wall) - started) / 1000;
    int mins = static_cast<int>(std::min<long long>(99, elapsed / 60));
    int secs = static_cast<int>(elapsed % 60);
    char text[64];
    if (recording.screen == "agent") {
        std::snprintf(text, sizeof(text), "REC %02d:%02d · :99", mins, secs);
    } else if (recording.screen == "user") {
        std::snprintf(text, sizeof(text), "REC %02d:%02d · :0", mins, secs);
    } else {
        std::snprintf(text, sizeof(text), "REC %02d:%02d", mins, secs);
    }

    auto* cs = cairo_image_surface_create_for_data(
        static_cast<unsigned char*>(r.buffer.data), CAIRO_FORMAT_ARGB32, w, h, w * 4);
    cairo_t* cr = cairo_create(cs);
    cairo_set_operator(cr, CAIRO_OPERATOR_SOURCE);
    cairo_set_source_rgba(cr, 0, 0, 0, 0);
    cairo_paint(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);
    cairo_set_antialias(cr, CAIRO_ANTIALIAS_BEST);

    const double pill_w = rec_pill.pill_w;
    const double pill_h = rec_pill.pill_h;
    const double pill_x = std::round((w - pill_w) / 2.0);
    const double pill_y = std::round((h - pill_h) / 2.0);
    const double radius = pill_h / 2.0;

    for (int i = 6; i >= 1; --i) {
        const double grow = static_cast<double>(i);
        roundedRect(cr, pill_x - grow, pill_y - grow + 2.0, pill_w + 2 * grow,
                    pill_h + 2 * grow, radius + grow);
        cairo_set_source_rgba(cr, 0.0, 0.0, 0.0, 0.045);
        cairo_fill(cr);
    }

    roundedRect(cr, pill_x, pill_y, pill_w, pill_h, radius);
    cairo_pattern_t* grad = cairo_pattern_create_linear(0, pill_y, 0, pill_y + pill_h);
    cairo_pattern_add_color_stop_rgba(grad, 0.0, 0.145, 0.102, 0.122, 0.95);
    cairo_pattern_add_color_stop_rgba(grad, 1.0, 0.078, 0.055, 0.071, 0.95);
    cairo_set_source(cr, grad);
    cairo_fill(cr);
    cairo_pattern_destroy(grad);

    roundedRect(cr, pill_x + 0.5, pill_y + 0.5, pill_w - 1.0, pill_h - 1.0, radius - 0.5);
    cairo_set_source_rgba(cr, 0.953, 0.545, 0.659, 0.42);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);

    const double pulse = 0.5 + 0.5 * std::sin(2.0 * M_PI * (static_cast<double>(wall) / kRecPulsePeriodMs));
    const double dot_x = pill_x + 12.0 + 3.5;
    const double dot_y = pill_y + pill_h / 2.0;
    const double dot_r = 3.0 * (0.86 + 0.14 * pulse);
    const double glow_r = 10.0;
    cairo_pattern_t* glow = cairo_pattern_create_radial(dot_x, dot_y, 0, dot_x, dot_y, glow_r);
    cairo_pattern_add_color_stop_rgba(glow, 0.0, 0.953, 0.545, 0.659, 0.38 + 0.28 * pulse);
    cairo_pattern_add_color_stop_rgba(glow, 0.45, 0.953, 0.545, 0.659, 0.12 + 0.12 * pulse);
    cairo_pattern_add_color_stop_rgba(glow, 1.0, 0.953, 0.545, 0.659, 0.0);
    cairo_set_source(cr, glow);
    cairo_arc(cr, dot_x, dot_y, glow_r, 0, 2.0 * M_PI);
    cairo_fill(cr);
    cairo_pattern_destroy(glow);
    cairo_set_source_rgba(cr, 0.953, 0.545, 0.659, 1.0);
    cairo_arc(cr, dot_x, dot_y, dot_r, 0, 2.0 * M_PI);
    cairo_fill(cr);

    PangoLayout* layout = makeTextLayout(cr, text, 12.5);
    const double text_x = pill_x + 12.0 + 7.0 + 8.0;
    const double text_y = pill_y + (pill_h - rec_pill.text_h) / 2.0;
    cairo_set_source_rgba(cr, 0.953, 0.965, 0.985, 0.96);
    cairo_move_to(cr, text_x, text_y);
    pango_cairo_show_layout(cr, layout);
    g_object_unref(layout);

    cairo_destroy(cr);
    cairo_surface_flush(cs);
    cairo_surface_destroy(cs);

    r.buffer.busy = true;
    wl_surface_attach(r.surface, r.buffer.buffer, 0, 0);
    wl_surface_damage(r.surface, 0, 0, w, h);
    wl_surface_commit(r.surface);
}

void App::drawHalo(HaloSurface& h, int64_t elapsed) {
    if (!h.configured || !h.surface) return;
    const int w = h.width > 0 ? h.width : kHaloSize;
    const int ht = h.height > 0 ? h.height : kHaloSize;
    if (h.buffer.busy) return;
    if (!ensureBuffer(h.buffer, w, ht)) return;

    auto* cs = cairo_image_surface_create_for_data(
        static_cast<unsigned char*>(h.buffer.data), CAIRO_FORMAT_ARGB32, w, ht, w * 4);
    cairo_t* cr = cairo_create(cs);
    cairo_set_operator(cr, CAIRO_OPERATOR_SOURCE);
    cairo_set_source_rgba(cr, 0, 0, 0, 0);
    cairo_paint(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);
    cairo_set_antialias(cr, CAIRO_ANTIALIAS_BEST);

    double r = 0, g = 0, b = 0;
    actionColor(h.kind, r, g, b);
    const double dur = static_cast<double>(std::max<int64_t>(h.duration_ms, 50));

    auto ring = [&](double delay, double start_r, double end_r, double line_w, double max_alpha) {
        const double q = (static_cast<double>(elapsed) - delay) / (dur - delay);
        if (q <= 0.0 || q >= 1.0) return;
        const double e = easeOutCubic(q);
        const double radius = start_r + (end_r - start_r) * e;
        const double alpha = max_alpha * std::pow(1.0 - q, 1.6);
        const double lw = line_w * (0.65 + 0.35 * (1.0 - q));
        cairo_new_sub_path(cr);
        cairo_arc(cr, h.cx, h.cy, radius, 0, 2.0 * M_PI);
        cairo_set_source_rgba(cr, r, g, b, alpha);
        cairo_set_line_width(cr, lw);
        cairo_stroke(cr);
    };
    ring(0.0, 8.0, 31.0, 2.6, 0.88);
    ring(kHaloSecondDelayMs, 6.0, 23.0, 2.0, 0.62);

    const double q = clamp01(static_cast<double>(elapsed) / dur);
    const double flash = 0.55 * (1.0 - q);
    if (flash > 0.0) {
        cairo_set_source_rgba(cr, r, g, b, flash);
        cairo_arc(cr, h.cx, h.cy, 3.0 * (1.0 - 0.3 * q), 0, 2.0 * M_PI);
        cairo_fill(cr);
    }

    cairo_destroy(cr);
    cairo_surface_flush(cs);
    cairo_surface_destroy(cs);

    h.buffer.busy = true;
    wl_surface_attach(h.surface, h.buffer.buffer, 0, 0);
    wl_surface_damage(h.surface, 0, 0, w, ht);
    wl_surface_commit(h.surface);
}

static std::vector<uint8_t> buildFrameArt(int w, int h) {
    if (w <= 2 * kFrameMargin + 4 || h <= 2 * kFrameMargin + 4) return {};
    std::vector<uint8_t> pixels(static_cast<size_t>(w) * h * 4, 0);
    auto* cs = cairo_image_surface_create_for_data(
        pixels.data(), CAIRO_FORMAT_ARGB32, w, h, w * 4);
    cairo_t* cr = cairo_create(cs);
    cairo_set_operator(cr, CAIRO_OPERATOR_SOURCE);
    cairo_set_source_rgba(cr, 0, 0, 0, 0);
    cairo_paint(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);
    cairo_set_antialias(cr, CAIRO_ANTIALIAS_BEST);
    cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);

    const double x = kFrameMargin;
    const double y = kFrameMargin;
    const double fw = w - 2.0 * kFrameMargin;
    const double fh = h - 2.0 * kFrameMargin;
    const double radius = kFrameRadius;

    // Авроровый градиент по диагонали: небесно-голубой → лаванда → мята.
    auto aurora = [&](double alpha) {
        cairo_pattern_t* g = cairo_pattern_create_linear(x, y, x + fw, y + fh);
        cairo_pattern_add_color_stop_rgba(g, 0.00, 0.541, 0.706, 0.973, 0.96 * alpha);
        cairo_pattern_add_color_stop_rgba(g, 0.42, 0.718, 0.741, 1.000, 0.96 * alpha);
        cairo_pattern_add_color_stop_rgba(g, 1.00, 0.560, 0.906, 0.847, 0.96 * alpha);
        return g;
    };

    // Мягкое свечение: вложенные широкие обводки одного скруглённого контура.
    for (int i = 8; i >= 1; --i) {
        const double lw = 2.0 + i * 1.7;
        const double a = 0.010 + 0.0028 * (8 - i);
        roundedRect(cr, x, y, fw, fh, radius);
        cairo_pattern_t* g = aurora(a);
        cairo_set_source(cr, g);
        cairo_set_line_width(cr, lw);
        cairo_stroke(cr);
        cairo_pattern_destroy(g);
    }

    // Тёмная подложка для контраста на светлых обоях.
    roundedRect(cr, x, y, fw, fh, radius);
    cairo_set_source_rgba(cr, 0.03, 0.05, 0.10, 0.28);
    cairo_set_line_width(cr, 3.0);
    cairo_stroke(cr);

    // Тонкая стеклянная кромка.
    roundedRect(cr, x, y, fw, fh, radius);
    cairo_pattern_t* g = aurora(0.92);
    cairo_set_source(cr, g);
    cairo_set_line_width(cr, 1.5);
    cairo_stroke(cr);
    cairo_pattern_destroy(g);

    // Внутренний световой блик.
    roundedRect(cr, x + 1.0, y + 1.0, fw - 2.0, fh - 2.0, radius - 1.0);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.15);
    cairo_set_line_width(cr, 0.8);
    cairo_stroke(cr);

    cairo_destroy(cr);
    cairo_surface_flush(cs);
    cairo_surface_destroy(cs);
    return pixels;
}

void App::drawFrame(MonitorFrame& f, int64_t steady, int64_t wall) {
    if (!f.frame_ready || f.art.empty()) return;
    if (steady - f.last_draw_steady < kFrameMs) return;
    const int w = f.monitor_width;
    const int h = f.monitor_height;
    const double elapsed = std::max<double>(0.0, static_cast<double>(steady - f.fade_start_steady));
    const double remaining = static_cast<double>(f.active_until_wall - wall);
    double fade = 1.0;
    if (elapsed < kFrameFadeInMs) fade *= easeOutCubic(elapsed / kFrameFadeInMs);
    if (remaining < kFrameFadeOutMs) fade *= easeOutCubic(clamp01(remaining / kFrameFadeOutMs));
    if (fade <= 0.0) return;

    const double pulse = 0.5 - 0.5 * std::cos(2.0 * M_PI * (elapsed / kFramePulsePeriodMs));
    const double dt = std::max<double>(0.0, static_cast<double>(steady - f.activity_steady));
    const double boost = std::exp(-dt / kFrameBoostMs);
    const double presence = clamp01(fade * (0.80 + 0.08 * pulse + 0.24 * boost));
    if (presence <= 0.002) return;
    f.last_draw_steady = steady;
    const float scale = static_cast<float>(presence);

    // Арт отрисован один раз в полном разрешении, поэтому каждый кадр
    // анимации — это только масштабирование альфы и копирование четырёх
    // узких полос и четырёх углов (в 16 раз меньше пикселей, чем весь экран).
    bool armed = false;
    for (auto& p : f.pieces) {
        if (!p.configured || !p.surface || p.buffer.busy) continue;
        const int pw = p.width;
        const int ph = p.height;
        if (pw <= 0 || ph <= 0) continue;
        if (!ensureBuffer(p.buffer, pw, ph)) continue;

        auto* dst = static_cast<uint8_t*>(p.buffer.data);
        for (int row = 0; row < ph; ++row) {
            const uint8_t* src = f.art.data() +
                (static_cast<size_t>(p.gy + row) * w + p.gx) * 4;
            uint8_t* d = dst + static_cast<size_t>(row) * pw * 4;
            const int count = pw * 4;
            for (int i = 0; i < count; ++i) {
                int v = static_cast<int>(src[i] * scale + 0.5f);
                d[i] = static_cast<uint8_t>(v > 255 ? 255 : v);
            }
        }
        p.buffer.busy = true;
        wl_surface_attach(p.surface, p.buffer.buffer, 0, 0);
        wl_surface_damage(p.surface, 0, 0, pw, ph);
        if (!armed && !f.frame_cb) {
            // Синхронизация с vblank композитора: без frame-callback
            // Hyprland отпускает shm-буфер сразу, и цикл перерисовки
            // крутится на полной скорости CPU вместо 60 fps.
            f.frame_cb = wl_surface_frame(p.surface);
            wl_callback_add_listener(f.frame_cb, &kFramePulseListener, &f);
            armed = true;
        }
        wl_surface_commit(p.surface);
    }
    if (armed) f.frame_ready = false;
}

void App::tick() {
    const int64_t wall = wallNowMs();
    const int64_t steady = steadyNowMs();

    if (banner && wall >= banner->active_until_wall) destroyBanner(false);
    if (frame && wall >= frame->active_until_wall) destroyFrame();

    if (!banner && state.active_until_ms > wall && state.active_until_ms != closed_banner_until) {
        if (Output* out = chooseBannerOutput()) createBanner(out, steady);
    }
    if (banner && banner->configured) drawBanner(*banner, steady, wall);
    if (!frame && state.active_until_ms > wall) {
        if (Output* out = chooseBannerOutput()) createFrame(out, steady, state.active_until_ms);
    }
    if (frame) drawFrame(*frame, steady, wall);

    if (!recording.active) {
        if (rec) destroyRec(false);
    } else {
        Output* want = chooseBannerOutput();
        if (rec && (!want || rec->output != want)) {
            destroyRec(false);
            if (want) createRec(want);
        } else if (!rec && want && wall >= rec_retry_after_wall) {
            createRec(want);
        }
        if (rec && rec->configured &&
            (rec_last_draw_wall == 0 || wall - rec_last_draw_wall >= kRecRedrawMs)) {
            drawRec(*rec, wall);
            rec_last_draw_wall = wall;
        }
    }

    for (size_t i = 0; i < halos.size();) {
        HaloSurface* h = halos[i].get();
        const int64_t elapsed = steady - h->start_steady;
        if (elapsed >= h->duration_ms) {
            destroyHalo(h);
            continue;
        }
        if (h->configured && steady - h->last_draw_steady >= kFrameMs) {
            h->last_draw_steady = steady;
            drawHalo(*h, elapsed);
        }
        ++i;
    }
}

int App::nextTimeoutMs() const {
    if (recording.active || rec) return kRecRedrawMs;
    if (banner || frame || !halos.empty()) return kFrameMs;
    return -1;
}

void App::teardown() {
    while (!halos.empty()) destroyHalo(halos.back().get());
    destroyFrame();
    destroyBanner(false);
    destroyRec(false);

    if (xdg_manager) { zxdg_output_manager_v1_destroy(xdg_manager); xdg_manager = nullptr; }
    if (layer_shell) { zwlr_layer_shell_v1_destroy(layer_shell); layer_shell = nullptr; }
    if (shm) { wl_shm_destroy(shm); shm = nullptr; }
    if (compositor) { wl_compositor_destroy(compositor); compositor = nullptr; }
    for (auto& o : outputs) {
        if (o->xdg) { zxdg_output_v1_destroy(o->xdg); o->xdg = nullptr; }
        if (o->wl) { wl_output_destroy(o->wl); o->wl = nullptr; }
    }
    outputs.clear();
    if (registry) { wl_registry_destroy(registry); registry = nullptr; }
    if (display) {
        wl_display_flush(display);
        wl_display_disconnect(display);
        display = nullptr;
    }
    if (inotify_fd >= 0) {
        ::close(inotify_fd);
        inotify_fd = -1;
    }
}

void printUsage(FILE* f) {
    std::fprintf(f,
                 "computer-use-overlay %s — индикатор работы агента на :0 (Wayland/Hyprland)\n"
                 "\n"
                 "Usage: computer-use-overlay [--version] [--help]\n"
                 "\n"
                 "Окружение:\n"
                 "  WAYLAND_DISPLAY     Wayland-сокет пользовательской сессии (:0)\n"
                 "  XDG_RUNTIME_DIR     runtime-каталог сессии\n"
                 "  CU_OVERLAY_STATE    путь state-файла (по умолчанию\n"
                 "                      /run/user/<uid>/computer-use/overlay.json)\n"
                 "  CU_OVERLAY_RECORDING путь индикатора записи (по умолчанию\n"
                 "                      recording.json рядом со state-файлом)\n",
                 kVersion);
}

} // namespace

int main(int argc, char** argv) {
    for (int i = 1; i < argc; ++i) {
        const std::string arg = argv[i];
        if (arg == "--help" || arg == "-h") {
            printUsage(stdout);
            return 0;
        }
        if (arg == "--version") {
            std::printf("computer-use-overlay %s\n", kVersion);
            return 0;
        }
        std::fprintf(stderr, "computer-use-overlay: неизвестный аргумент %s\n", arg.c_str());
        printUsage(stderr);
        return 2;
    }

    std::signal(SIGPIPE, SIG_IGN);
    struct sigaction sa {};
    sa.sa_handler = onSignal;
    sigemptyset(&sa.sa_mask);
    sa.sa_flags = 0;
    sigaction(SIGINT, &sa, nullptr);
    sigaction(SIGTERM, &sa, nullptr);
    sigaction(SIGHUP, &sa, nullptr);

    App app;
    app.pill = computePillMetrics();
    app.rec_pill = computeRecPillMetrics();

    std::string err;
    if (!app.connectWayland(err)) {
        std::fprintf(stderr, "computer-use-overlay: %s\n", err.c_str());
        return 1;
    }
    if (!app.setupInotify(err)) {
        std::fprintf(stderr, "computer-use-overlay: %s\n", err.c_str());
        return 1;
    }

    app.loadState();
    app.loadRecording();

    int exit_code = 0;
    while (g_running) {
        app.tick();
        if (wl_display_flush(app.display) < 0 && errno != EAGAIN) {
            std::fprintf(stderr, "computer-use-overlay: wl_display_flush: %s\n", std::strerror(errno));
            exit_code = 1;
            break;
        }
        while (wl_display_prepare_read(app.display) != 0) {
            if (wl_display_dispatch_pending(app.display) < 0) {
                std::fprintf(stderr, "computer-use-overlay: ошибка Wayland dispatch\n");
                exit_code = 1;
                break;
            }
        }
        if (exit_code) break;

        pollfd fds[2];
        fds[0] = {wl_display_get_fd(app.display), POLLIN, 0};
        fds[1] = {app.inotify_fd, POLLIN, 0};
        const int timeout = app.nextTimeoutMs();
        const int pr = ::poll(fds, 2, timeout);
        if (pr < 0) {
            const int e = errno;
            wl_display_cancel_read(app.display);
            if (e == EINTR) continue;
            std::fprintf(stderr, "computer-use-overlay: poll: %s\n", std::strerror(e));
            exit_code = 1;
            break;
        }
        if (fds[0].revents & POLLIN) {
            if (wl_display_read_events(app.display) < 0) {
                std::fprintf(stderr, "computer-use-overlay: ошибка чтения событий Wayland (%s)\n",
                             std::strerror(wl_display_get_error(app.display)));
                exit_code = 1;
                break;
            }
            if (wl_display_dispatch_pending(app.display) < 0) {
                std::fprintf(stderr, "computer-use-overlay: ошибка обработки событий Wayland\n");
                exit_code = 1;
                break;
            }
        } else {
            wl_display_cancel_read(app.display);
        }
        if (fds[0].revents & (POLLERR | POLLHUP | POLLNVAL)) {
            std::fprintf(stderr, "computer-use-overlay: соединение с Wayland потеряно\n");
            exit_code = 1;
            break;
        }
        if (fds[1].revents & POLLIN) app.drainInotify();
    }

    app.teardown();
    return exit_code;
}
