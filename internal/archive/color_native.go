//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -llcms2
#include <lcms2.h>
#include <stdint.h>

// RGB output needs a real conversion for CMYK/gray inputs, and before
// flattening transparency. Do not let extra channels become part of the
// colour transform. The fourth byte stays in place for gray/RGBA.
static cmsHTRANSFORM toSRGB(cmsHPROFILE src, cmsUInt32Number format) {
    if (!src) return NULL;
    cmsHPROFILE dst = cmsCreate_sRGBProfile();
    cmsHTRANSFORM transform = NULL;
    if (dst) {
        transform = cmsCreateTransform(src, format, dst, TYPE_RGBA_8,
                                       INTENT_RELATIVE_COLORIMETRIC, format == TYPE_RGBA_8 ? 0 : cmsFLAGS_NOOPTIMIZE);
        cmsCloseProfile(dst);
    }
    cmsCloseProfile(src);
    return transform;
}

static cmsHTRANSFORM fromICC(const void *data, uint32_t size, int cmyk) {
    cmsHPROFILE src = cmsOpenProfileFromMem(data, size);
    if (!src) return NULL;
    cmsUInt32Number format = TYPE_RGBA_8;
    if (cmyk) format = TYPE_CMYK_8_REV;
    else if (cmsGetColorSpace(src) == cmsSigGrayData) format = TYPE_GRAY_8 | EXTRA_SH(3);
    return toSRGB(src, format);
}

static cmsHTRANSFORM fromPrimaries(const uint32_t *xy, uint32_t gamma) {
    cmsCIExyY coords[4];
    for (int i = 0; i < 4; ++i) {
        if (!xy[2*i+1] || xy[2*i] > 100000 || xy[2*i+1] > 100000-xy[2*i]) return NULL;
        coords[i] = (cmsCIExyY){xy[2*i]/100000., xy[2*i+1]/100000., 1.};
    }
    cmsCIExyYTRIPLE primaries = {coords[1], coords[2], coords[3]};
    const double srgb[] = {2.4, 1./1.055, .055/1.055, 1./12.92, .04045};
    cmsToneCurve *curve = gamma ? cmsBuildGamma(NULL, 100000./gamma) : cmsBuildParametricToneCurve(NULL, 4, srgb);
    if (!curve) return NULL;
    cmsToneCurve *curves[3] = {curve, curve, curve};
    cmsHPROFILE src = cmsCreateRGBProfile(&coords[0], &primaries, curves);
    cmsFreeToneCurve(curve);
    return toSRGB(src, TYPE_RGBA_8);
}
*/
import "C"

import (
	"image"
	"runtime/cgo"
	"unsafe"
)

//export mgCMYKTransform
func mgCMYKTransform(input C.uintptr_t) unsafe.Pointer {
	p := cgo.Handle(input).Value().(*thumbnailInput).opts.Profile
	if p == nil || !p.CMYK() {
		return nil
	}
	return unsafe.Pointer(C.fromICC(unsafe.Pointer(&p.icc[0]), C.uint32_t(len(p.icc)), 1))
}

func (p ColorProfile) convertICC(img *image.NRGBA) bool {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if !validPixelBuffer(w, h, img.Stride, len(img.Pix)) {
		return false
	}
	var t C.cmsHTRANSFORM
	if len(p.icc) > 0 {
		t = C.fromICC(unsafe.Pointer(&p.icc[0]), C.uint32_t(len(p.icc)), 0)
	} else {
		t = C.fromPrimaries((*C.uint32_t)(&p.chroma[0]), C.uint32_t(p.gamma))
	}
	if t == nil {
		return false
	}
	defer C.cmsDeleteTransform(t)
	pixels := unsafe.Pointer(&img.Pix[0])
	C.cmsDoTransformLineStride(t, pixels, pixels, C.cmsUInt32Number(w), C.cmsUInt32Number(h), C.cmsUInt32Number(img.Stride), C.cmsUInt32Number(img.Stride), 0, 0)
	return true
}
