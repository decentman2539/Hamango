# Run from the unpacked libpng source directory. Reuse the upstream object
# list, generated configuration and build rules, including for new releases.
include scripts/makefile.linux

CPPFLAGS = -I. -I../zlib
CFLAGS = -O3 -fPIC
ARCH := $(firstword $(subst -, ,$(shell $(CC) -dumpmachine)))
EXTRA = filters.o
ifeq ($(ARCH),x86_64)
LOCAL_CPPFLAGS = -DPNG_INTEL_SSE_OPT=1
EXTRA += intel/intel_init.o intel/filter_sse2_intrinsics.o
else ifeq ($(ARCH),aarch64)
LOCAL_CPPFLAGS =
EXTRA += arm/arm_init.o arm/filter_neon_intrinsics.o arm/palette_neon_intrinsics.o
endif

# Only the dispatch site gets our entry point. filters.c sees libpng's own
# SSE2/NEON initializer and calls it before installing the gray handlers.
pngrutil.o: private LOCAL_CPPFLAGS = $(NOHWOPT) -DPNG_FILTER_OPTIMIZATIONS=hamango_png_filters
$(EXTRA): pnglibconf.h
OBJS += $(EXTRA)
libpng.a: $(EXTRA)

check: libpng.a
	$(CC) $(CPPFLAGS) $(LOCAL_CPPFLAGS) $(CFLAGS) filters_test.c libpng.a ../zlib/libz.a -lm -o filters_test
	./filters_test
