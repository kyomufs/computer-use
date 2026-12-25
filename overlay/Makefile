WAYLAND_SCANNER ?= wayland-scanner
PKG_CONFIG ?= pkg-config
CC ?= gcc
CXX ?= g++
CFLAGS ?= -O2 -g
CXXFLAGS ?= -O2 -g
CPPFLAGS += -Isrc -Iproto
WAYLAND_CFLAGS := $(shell $(PKG_CONFIG) --cflags wayland-client)
WAYLAND_LIBS := $(shell $(PKG_CONFIG) --libs wayland-client)
CPPFLAGS += $(WAYLAND_CFLAGS) $(shell $(PKG_CONFIG) --cflags cairo pangocairo nlohmann_json)
LDLIBS += $(WAYLAND_LIBS) $(shell $(PKG_CONFIG) --libs cairo pangocairo)

WLR_PROTOCOLS_DIR ?= /usr/share/wlr-protocols
WP_PROTOCOLS_DIR ?= /usr/share/wayland-protocols

PROTO_DIR := proto
GEN_H := $(PROTO_DIR)/wlr-layer-shell-unstable-v1-client-protocol.h \
	$(PROTO_DIR)/xdg-output-unstable-v1-client-protocol.h
GEN_C := $(PROTO_DIR)/wlr-layer-shell-unstable-v1-protocol.c \
	$(PROTO_DIR)/xdg-output-unstable-v1-protocol.c \
	$(PROTO_DIR)/xdg-shell-protocol.c
GEN_O := $(GEN_C:.c=.o)

all: computer-use-overlay

$(PROTO_DIR):
	mkdir -p $@

# Параметр generated-заголовка называется `namespace`; для C++ он запрещён.
$(PROTO_DIR)/wlr-layer-shell-unstable-v1-client-protocol.h: $(WLR_PROTOCOLS_DIR)/unstable/wlr-layer-shell-unstable-v1.xml | $(PROTO_DIR)
	$(WAYLAND_SCANNER) client-header $< $@
	sed -i 's/\bnamespace\b/namespace_/g' $@

$(PROTO_DIR)/wlr-layer-shell-unstable-v1-protocol.c: $(WLR_PROTOCOLS_DIR)/unstable/wlr-layer-shell-unstable-v1.xml | $(PROTO_DIR)
	$(WAYLAND_SCANNER) private-code $< $@

$(PROTO_DIR)/xdg-output-unstable-v1-client-protocol.h: $(WP_PROTOCOLS_DIR)/unstable/xdg-output/xdg-output-unstable-v1.xml | $(PROTO_DIR)
	$(WAYLAND_SCANNER) client-header $< $@

$(PROTO_DIR)/xdg-output-unstable-v1-protocol.c: $(WP_PROTOCOLS_DIR)/unstable/xdg-output/xdg-output-unstable-v1.xml | $(PROTO_DIR)
	$(WAYLAND_SCANNER) private-code $< $@

$(PROTO_DIR)/xdg-shell-protocol.c: $(WP_PROTOCOLS_DIR)/stable/xdg-shell/xdg-shell.xml | $(PROTO_DIR)
	$(WAYLAND_SCANNER) private-code $< $@

$(PROTO_DIR)/%.o: $(PROTO_DIR)/%.c
	$(CC) $(WAYLAND_CFLAGS) $(CFLAGS) -c $< -o $@

computer-use-overlay: src/main.cpp $(GEN_H) $(GEN_O)
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) -std=c++20 -Wall -Wextra -o $@ src/main.cpp $(GEN_O) $(LDLIBS)

clean:
	rm -rf $(PROTO_DIR) computer-use-overlay

.PHONY: all clean
