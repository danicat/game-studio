// Copyright 2026 Daniela Petruzalek
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build darwin && cgo

package media

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework AVFoundation -framework CoreMedia -framework CoreGraphics -framework ImageIO -framework UniformTypeIdentifiers

#import <Foundation/Foundation.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ImageIO/ImageIO.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#include <stdlib.h>

static int extract_mp4_frames_avfoundation(const char* mp4_cstr, const char* out_dir_cstr, int fps, char** err_out) {
	@autoreleasepool {
		if (fps <= 0) {
			fps = 12;
		}
		NSString* mp4Path = [NSString stringWithUTF8String:mp4_cstr];
		NSString* outDir = [NSString stringWithUTF8String:out_dir_cstr];
		NSURL* fileURL = [NSURL fileURLWithPath:mp4Path];

		AVURLAsset* asset = [AVURLAsset URLAssetWithURL:fileURL options:@{AVURLAssetPreferPreciseDurationAndTimingKey: @YES}];
		CMTime duration = [asset duration];
		double durSec = CMTimeGetSeconds(duration);
		if (!isfinite(durSec) || durSec <= 0.0) {
			if (err_out) *err_out = strdup("AVFoundation could not read a valid video duration");
			return -1;
		}

		AVAssetImageGenerator* gen = [[AVAssetImageGenerator alloc] initWithAsset:asset];
		gen.appliesPreferredTrackTransform = YES;
		gen.requestedTimeToleranceBefore = kCMTimeZero;
		gen.requestedTimeToleranceAfter = kCMTimeZero;

		int totalFrames = (int)floor(durSec * (double)fps);
		if (totalFrames < 1) {
			totalFrames = 1;
		}
		if (totalFrames > 240) {
			totalFrames = 240;
		}

		int written = 0;
		for (int i = 0; i < totalFrames; i++) {
			double tSec = ((double)i + 0.5) / (double)fps;
			if (tSec >= durSec) {
				tSec = durSec - 0.001;
				if (tSec < 0) tSec = 0;
			}
			CMTime reqTime = CMTimeMakeWithSeconds(tSec, 600);
			__block CGImageRef cgImg = NULL;
			dispatch_semaphore_t sem = dispatch_semaphore_create(0);
			[gen generateCGImageAsynchronouslyForTime:reqTime completionHandler:^(CGImageRef image, CMTime actualTime, NSError* error) {
				if (image) {
					cgImg = CGImageRetain(image);
				}
				dispatch_semaphore_signal(sem);
			}];
			dispatch_semaphore_wait(sem, DISPATCH_TIME_FOREVER);
			if (!cgImg) {
				continue;
			}

			NSString* frameName = [NSString stringWithFormat:@"frame_%04d.png", written + 1];
			NSString* outPath = [outDir stringByAppendingPathComponent:frameName];
			NSURL* outURL = [NSURL fileURLWithPath:outPath];
			CGImageDestinationRef dest = CGImageDestinationCreateWithURL((__bridge CFURLRef)outURL, (__bridge CFStringRef)UTTypePNG.identifier, 1, NULL);
			if (!dest) {
				CGImageRelease(cgImg);
				if (err_out) *err_out = strdup("AVFoundation failed to create PNG destination");
				return -2;
			}
			CGImageDestinationAddImage(dest, cgImg, nil);
			BOOL ok = CGImageDestinationFinalize(dest);
			CFRelease(dest);
			CGImageRelease(cgImg);
			if (!ok) {
				if (err_out) *err_out = strdup("AVFoundation failed to write PNG frame");
				return -3;
			}
			written++;
		}

		if (written == 0) {
			if (err_out) *err_out = strdup("AVFoundation decoded zero frames from MP4");
			return -4;
		}
		return written;
	}
}
*/
import "C"

import (
	"context"
	"fmt"
	"image"
	"os"
	"unsafe"
)

func nativeExtractorAvailable() bool {
	return true
}

func extractFramesNative(ctx context.Context, mp4Path string, fps int) ([]*image.RGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "agy-omni-avf-*")
	if err != nil {
		return nil, fmt.Errorf("create temp frame dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	cMP4 := C.CString(mp4Path)
	defer C.free(unsafe.Pointer(cMP4))
	cDir := C.CString(tmpDir)
	defer C.free(unsafe.Pointer(cDir))
	var cErr *C.char

	res := C.extract_mp4_frames_avfoundation(cMP4, cDir, C.int(fps), &cErr)
	if res < 0 {
		msg := "unknown AVFoundation error"
		if cErr != nil {
			msg = C.GoString(cErr)
			C.free(unsafe.Pointer(cErr))
		}
		return nil, fmt.Errorf("macOS AVFoundation frame extraction failed: %s", msg)
	}
	if cErr != nil {
		C.free(unsafe.Pointer(cErr))
	}

	return loadExtractedPNGDir(tmpDir)
}
