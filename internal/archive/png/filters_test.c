/* Check the actual dispatch table in the linked libpng, not a second copy
 * of the optimized predictor. This runs once when building the libraries. */
#include "pngpriv.h"
#include <assert.h>

int main(void) {
    png_struct gray = {0}, indexed = {0};
    gray.bit_depth = gray.pixel_depth = indexed.bit_depth = indexed.pixel_depth = 8;
    gray.color_type = PNG_COLOR_TYPE_GRAY;
    indexed.color_type = PNG_COLOR_TYPE_PALETTE;
    png_row_info info = {.width = 2, .rowbytes = 2, .pixel_depth = 8};
    /* Match libpng's row padding: NEON Up reads and writes a full vector. */
    png_byte row[16] = {0}, above[16] = {0};
    png_read_filter_row(&gray, &info, row, above, PNG_FILTER_VALUE_UP);
    png_read_filter_row(&indexed, &info, row, above, PNG_FILTER_VALUE_UP);
    assert(gray.read_filter[PNG_FILTER_VALUE_UP-1] == indexed.read_filter[PNG_FILTER_VALUE_UP-1]);
    for (int i = PNG_FILTER_VALUE_SUB; i < PNG_FILTER_VALUE_LAST; i++) {
        if (i != PNG_FILTER_VALUE_UP)
            assert(gray.read_filter[i-1] != indexed.read_filter[i-1]);
    }
    assert(strstr(zlibVersion(), "zlib-ng") != NULL);

    /* First byte reconstructs a; the second has a zero residual, so it
     * must equal the PNG spec predictor, including the a,b,c tie order. */
    for (int a = 0; a < 256; a++)
        for (int b = 0; b < 256; b++)
            for (int c = 0; c < 256; c++) {
                int p = a+b-c, da = abs(p-a), db = abs(p-b), dc = abs(p-c);
                int want = da <= db && da <= dc ? a : db <= dc ? b : c;
                above[0] = c;
                above[1] = b;
                row[0] = a-c;
                row[1] = 0;
                png_read_filter_row(&gray, &info, row, above, PNG_FILTER_VALUE_PAETH);
                assert(row[0] == a && row[1] == want);
            }
}
