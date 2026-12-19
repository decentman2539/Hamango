/* Compiled inside the pinned libpng build, never against installed headers. */
#include "pngpriv.h"

static void gray_sub(png_row_infop info, png_bytep row, png_const_bytep above) {
    (void)above;
    png_byte left = 0;
    for (size_t x = 0; x < info->rowbytes; x++) {
        left += row[x];
        row[x] = left;
    }
}

static void gray_average(png_row_infop info, png_bytep row, png_const_bytep above) {
    png_byte left = 0;
    for (size_t x = 0; x < info->rowbytes; x++) {
        left = row[x] + (left + above[x]) / 2;
        row[x] = left;
    }
}

static void gray_paeth(png_row_infop info, png_bytep row, png_const_bytep above) {
    png_byte left = 0, corner = 0;
    for (size_t x = 0; x < info->rowbytes; x++) {
        int up = above[x];
        // Equivalent to the PNG distance test (stb_image's Paeth predictor).
        // Use signed int until adding the residual; equality favors left/up.
        int threshold = 3 * corner - (left + up);
        int lo = left < up ? left : up;
        int hi = left > up ? left : up;
        int predictor = threshold <= lo ? hi : threshold >= hi ? lo : corner;
        left = row[x] + predictor;
        row[x] = left;
        corner = up;
    }
}

void hamango_png_filters(png_structp png, unsigned int bpp) {
#ifdef PNG_FILTER_OPTIMIZATIONS
    // Keep libpng's architecture-specific handlers for other pixel formats.
    PNG_FILTER_OPTIMIZATIONS(png, bpp);
#endif
    if (bpp != 1 || png->bit_depth != 8 || png->color_type != PNG_COLOR_TYPE_GRAY)
        return;
    png->read_filter[PNG_FILTER_VALUE_SUB-1] = gray_sub;
    png->read_filter[PNG_FILTER_VALUE_AVG-1] = gray_average;
    png->read_filter[PNG_FILTER_VALUE_PAETH-1] = gray_paeth;
}
