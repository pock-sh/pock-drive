#define GL_SILENCE_DEPRECATION 1

#import <Cocoa/Cocoa.h>
#import <OpenGL/gl3.h>
#import <AVKit/AVKit.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreMedia/CoreMedia.h>
#import <PDFKit/PDFKit.h>
#import <QuartzCore/QuartzCore.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

// ============================================================================
// Part 1: Native macOS GPU GLSL Shader Engine (OpenGL 3.2 Core Offscreen FBO)
// ============================================================================

static NSOpenGLContext *gGlCtx = nil;
static GLuint gFbo = 0;
static GLuint gRbo = 0;
static GLuint gVao = 0;
static GLuint gProg = 0;
static int32_t gFboW = 0;
static int32_t gFboH = 0;
static NSString *gLastGlslSrc = nil;
static GLint gURes = -1, gUTime = -1, gUAccent = -1, gUBg = -1, gUDark = -1;

static const char *kFullscreenVS =
    "#version 330 core\n"
    "const vec2 P[3] = vec2[3](vec2(-1.0,-1.0), vec2(3.0,-1.0), vec2(-1.0,3.0));\n"
    "void main() { gl_Position = vec4(P[gl_VertexID], 0.0, 1.0); }\n";

static BOOL pock_gl_ensure_context(int32_t w, int32_t h) {
    if (!gGlCtx) {
        NSOpenGLPixelFormatAttribute attrs[] = {
            NSOpenGLPFAOpenGLProfile, NSOpenGLProfileVersion3_2Core,
            NSOpenGLPFAColorSize, 24,
            NSOpenGLPFAAlphaSize, 8,
            NSOpenGLPFAAccelerated,
            NSOpenGLPFAAllowOfflineRenderers,
            0
        };
        NSOpenGLPixelFormat *pf = [[NSOpenGLPixelFormat alloc] initWithAttributes:attrs];
        if (!pf) {
            NSOpenGLPixelFormatAttribute fallback[] = {
                NSOpenGLPFAOpenGLProfile, NSOpenGLProfileVersion3_2Core,
                NSOpenGLPFAColorSize, 24,
                NSOpenGLPFAAlphaSize, 8,
                0
            };
            pf = [[NSOpenGLPixelFormat alloc] initWithAttributes:fallback];
        }
        if (!pf) return NO;
        gGlCtx = [[NSOpenGLContext alloc] initWithFormat:pf shareContext:nil];
        if (!gGlCtx) return NO;
        [gGlCtx makeCurrentContext];
        glGenVertexArrays(1, &gVao);
        glGenFramebuffers(1, &gFbo);
        glGenRenderbuffers(1, &gRbo);
    } else {
        [gGlCtx makeCurrentContext];
    }

    if (gFboW != w || gFboH != h) {
        glBindFramebuffer(GL_FRAMEBUFFER, gFbo);
        glBindRenderbuffer(GL_RENDERBUFFER, gRbo);
        glRenderbufferStorage(GL_RENDERBUFFER, GL_RGBA8, w, h);
        glFramebufferRenderbuffer(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_RENDERBUFFER, gRbo);
        if (glCheckFramebufferStatus(GL_FRAMEBUFFER) != GL_FRAMEBUFFER_COMPLETE) {
            return NO;
        }
        gFboW = w;
        gFboH = h;
    }
    return YES;
}

int32_t pock_gl_shader_compile(const char *user_glsl, char *err_buf, int32_t err_cap) {
    @autoreleasepool {
        if (!user_glsl) return -1;
        NSString *srcStr = [NSString stringWithUTF8String:user_glsl];
        if (!srcStr) return -1;
        if (gProg != 0 && gLastGlslSrc != nil && [gLastGlslSrc isEqualToString:srcStr]) {
            if (err_buf && err_cap > 0) err_buf[0] = 0;
            return 0;
        }
        if (!pock_gl_ensure_context(400, 225)) {
            if (err_buf && err_cap > 0) snprintf(err_buf, (size_t)err_cap, "macOS OpenGL 3.2 Core context unavailable");
            return -1;
        }

        NSString *fsWrapped = [NSString stringWithFormat:
            @"#version 330 core\n"
            @"uniform vec2 iResolution;\n"
            @"uniform float iTime;\n"
            @"uniform vec3 iAccent;\n"
            @"uniform vec3 iBg;\n"
            @"uniform float iDark;\n"
            @"out vec4 _pockOut;\n"
            @"%@\n"
            @"void main() {\n"
            @"    vec4 col = vec4(iBg, 1.0);\n"
            @"    mainImage(col, gl_FragCoord.xy);\n"
            @"    _pockOut = vec4(clamp(col.b, 0.0, 1.0), clamp(col.g, 0.0, 1.0), clamp(col.r, 0.0, 1.0), 1.0);\n"
            @"}\n", srcStr];

        const char *fsCStr = [fsWrapped UTF8String];
        GLuint vs = glCreateShader(GL_VERTEX_SHADER);
        glShaderSource(vs, 1, &kFullscreenVS, NULL);
        glCompileShader(vs);

        GLuint fs = glCreateShader(GL_FRAGMENT_SHADER);
        glShaderSource(fs, 1, &fsCStr, NULL);
        glCompileShader(fs);

        GLint ok = 0;
        glGetShaderiv(fs, GL_COMPILE_STATUS, &ok);
        if (!ok) {
            if (err_buf && err_cap > 0) {
                GLsizei len = 0;
                glGetShaderInfoLog(fs, err_cap - 1, &len, err_buf);
                err_buf[len < err_cap ? len : err_cap - 1] = 0;
            }
            glDeleteShader(vs);
            glDeleteShader(fs);
            return -1;
        }

        GLuint nextProg = glCreateProgram();
        glAttachShader(nextProg, vs);
        glAttachShader(nextProg, fs);
        glLinkProgram(nextProg);
        glDeleteShader(vs);
        glDeleteShader(fs);

        glGetProgramiv(nextProg, GL_LINK_STATUS, &ok);
        if (!ok) {
            if (err_buf && err_cap > 0) {
                GLsizei len = 0;
                glGetProgramInfoLog(nextProg, err_cap - 1, &len, err_buf);
                err_buf[len < err_cap ? len : err_cap - 1] = 0;
            }
            glDeleteProgram(nextProg);
            return -1;
        }

        if (gProg != 0) glDeleteProgram(gProg);
        gProg = nextProg;
        gLastGlslSrc = [srcStr copy];
        gURes = glGetUniformLocation(gProg, "iResolution");
        gUTime = glGetUniformLocation(gProg, "iTime");
        gUAccent = glGetUniformLocation(gProg, "iAccent");
        gUBg = glGetUniformLocation(gProg, "iBg");
        gUDark = glGetUniformLocation(gProg, "iDark");
        if (err_buf && err_cap > 0) err_buf[0] = 0;
        return 0;
    }
}

int32_t pock_gl_shader_render(
    int32_t w, int32_t h, float time_sec,
    float ar, float ag, float ab,
    float br, float bg, float bb,
    int32_t is_dark,
    uint8_t *out_rgba, int32_t out_len
) {
    @autoreleasepool {
        if (!gProg || !out_rgba || w <= 0 || h <= 0 || out_len < w * h * 4) return -1;
        if (!pock_gl_ensure_context(w, h)) return -1;

        glBindFramebuffer(GL_FRAMEBUFFER, gFbo);
        glViewport(0, 0, w, h);
        glUseProgram(gProg);
        if (gURes >= 0) glUniform2f(gURes, (float)w, (float)h);
        if (gUTime >= 0) glUniform1f(gUTime, time_sec);
        if (gUAccent >= 0) glUniform3f(gUAccent, ar, ag, ab);
        if (gUBg >= 0) glUniform3f(gUBg, br, bg, bb);
        if (gUDark >= 0) glUniform1f(gUDark, is_dark ? 1.0f : 0.0f);

        glBindVertexArray(gVao);
        glDrawArrays(GL_TRIANGLES, 0, 3);
        glPixelStorei(GL_PACK_ALIGNMENT, 1);
        glReadPixels(0, 0, w, h, GL_RGBA, GL_UNSIGNED_BYTE, out_rgba);
        return 0;
    }
}

// ============================================================================
// Part 2: Native Embedded macOS Plex-Grade Cinema Player & Document Portal
//         (Custom AVPlayerLayer Cinema HUD, PDFKit PDFView, NSImageView)
// ============================================================================

#import <QuartzCore/QuartzCore.h>

static NSString *pock_fmt_time(double sec) {
    if (!isfinite(sec) || sec < 0.0) sec = 0.0;
    NSInteger s = (NSInteger)floor(sec);
    NSInteger h = s / 3600;
    NSInteger m = (s % 3600) / 60;
    NSInteger r = s % 60;
    if (h > 0) return [NSString stringWithFormat:@"%ld:%02ld:%02ld", (long)h, (long)m, (long)r];
    return [NSString stringWithFormat:@"%ld:%02ld", (long)m, (long)r];
}

static NSColor *pock_color_from_hex(NSString *hexStr) {
    if (!hexStr || hexStr.length < 6) return [NSColor colorWithRed:0.22 green:0.74 blue:0.97 alpha:1.0];
    NSString *clean = [hexStr stringByReplacingOccurrencesOfString:@"#" withString:@""];
    unsigned int val = 0;
    [[NSScanner scannerWithString:clean] scanHexInt:&val];
    CGFloat r = ((val >> 16) & 0xFF) / 255.0;
    CGFloat g = ((val >> 8) & 0xFF) / 255.0;
    CGFloat b = (val & 0xFF) / 255.0;
    return [NSColor colorWithRed:r green:g blue:b alpha:1.0];
}

static NSString *pock_progress_file_path(void) {
    NSString *dir = [NSHomeDirectory() stringByAppendingPathComponent:@".config/pock-drive"];
    [[NSFileManager defaultManager] createDirectoryAtPath:dir withIntermediateDirectories:YES attributes:nil error:nil];
    return [dir stringByAppendingPathComponent:@"watch_progress.json"];
}

static NSMutableDictionary *pock_load_progress_map(void) {
    NSData *d = [NSData dataWithContentsOfFile:pock_progress_file_path()];
    if (!d) return [NSMutableDictionary dictionary];
    id obj = [NSJSONSerialization JSONObjectWithData:d options:NSJSONReadingMutableContainers error:nil];
    return [obj isKindOfClass:[NSMutableDictionary class]] ? obj : [NSMutableDictionary dictionary];
}

static void pock_save_progress(NSString *nodeId, double cur, double dur) {
    if (!nodeId || nodeId.length == 0 || !isfinite(dur) || dur < 15.0) return;
    NSMutableDictionary *map = pock_load_progress_map();
    if (cur / dur >= 0.94 || cur < 5.0) {
        [map removeObjectForKey:nodeId];
    } else {
        map[nodeId] = @{@"t": @(floor(cur)), @"dur": @(floor(dur)), @"updated": @((long long)[[NSDate date] timeIntervalSince1970])};
    }
    NSData *out = [NSJSONSerialization dataWithJSONObject:map options:0 error:nil];
    if (out) [out writeToFile:pock_progress_file_path() atomically:YES];
}

static double pock_parse_ts_str(NSString *ts) {
    NSString *c = [[ts stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]]
                   stringByReplacingOccurrencesOfString:@"," withString:@"."];
    NSArray<NSString *> *parts = [c componentsSeparatedByString:@":"];
    if (parts.count == 3) {
        return parts[0].doubleValue * 3600.0 + parts[1].doubleValue * 60.0 + parts[2].doubleValue;
    } else if (parts.count == 2) {
        return parts[0].doubleValue * 60.0 + parts[1].doubleValue;
    }
    return 0.0;
}

static NSArray<NSDictionary *> *pock_parse_subtitles(NSString *raw) {
    if (!raw || raw.length == 0) return @[];
    NSString *norm = [[raw stringByReplacingOccurrencesOfString:@"\r\n" withString:@"\n"]
                      stringByReplacingOccurrencesOfString:@"\r" withString:@"\n"];
    NSArray<NSString *> *lines = [norm componentsSeparatedByString:@"\n"];
    NSMutableArray<NSDictionary *> *cues = [NSMutableArray array];
    for (NSUInteger i = 0; i < lines.count; i++) {
        NSString *ln = lines[i];
        NSRange arrow = [ln rangeOfString:@"-->"];
        if (arrow.location == NSNotFound) continue;
        NSString *left = [ln substringToIndex:arrow.location];
        NSString *right = [ln substringFromIndex:NSMaxRange(arrow)];
        NSArray<NSString *> *rParts = [[right stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceCharacterSet]] componentsSeparatedByCharactersInSet:[NSCharacterSet whitespaceCharacterSet]];
        double start = pock_parse_ts_str(left);
        double end = pock_parse_ts_str(rParts.firstObject ?: @"0");
        NSMutableArray<NSString *> *txt = [NSMutableArray array];
        i++;
        while (i < lines.count) {
            NSString *tl = [lines[i] stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
            if (tl.length == 0) break;
            // Strip simple HTML tags like <i>...</i>
            NSRegularExpression *re = [NSRegularExpression regularExpressionWithPattern:@"<[^>]+>" options:0 error:nil];
            tl = [re stringByReplacingMatchesInString:tl options:0 range:NSMakeRange(0, tl.length) withTemplate:@""];
            if (tl.length > 0) [txt addObject:tl];
            i++;
        }
        if (txt.count > 0) {
            [cues addObject:@{@"start": @(start), @"end": @(end), @"text": [txt componentsJoinedByString:@"\n"]}];
        }
    }
    return cues;
}

// Pending player -> Rust action queue (0=none, 1=next, 2=prev, 3=close)
static int gPortalPendingAction = 0;

// ---- Custom Precision Scrub Bar ----
@interface PockCinemaScrubBar : NSView
@property (nonatomic, assign) double progress;
@property (nonatomic, assign) double buffered;
@property (nonatomic, assign) double duration;
@property (nonatomic, strong) NSColor *accentColor;
@property (nonatomic, copy) void (^onScrub)(double frac, BOOL finished);
@property (nonatomic, assign) BOOL hovered;
@property (nonatomic, assign) BOOL dragging;
@property (nonatomic, assign) CGFloat hoverFrac;
@property (nonatomic, strong) NSTextField *hoverTip;
@end

@implementation PockCinemaScrubBar
- (instancetype)initWithFrame:(NSRect)frame {
    if ((self = [super initWithFrame:frame])) {
        _accentColor = [NSColor colorWithRed:0.22 green:0.74 blue:0.97 alpha:1.0];
        NSTrackingArea *ta = [[NSTrackingArea alloc] initWithRect:NSZeroRect
            options:(NSTrackingMouseEnteredAndExited | NSTrackingMouseMoved | NSTrackingActiveInKeyWindow | NSTrackingInVisibleRect)
            owner:self userInfo:nil];
        [self addTrackingArea:ta];

        _hoverTip = [NSTextField labelWithString:@"0:00"];
        _hoverTip.wantsLayer = YES;
        _hoverTip.layer.backgroundColor = [NSColor colorWithRed:0.05 green:0.05 blue:0.08 alpha:0.92].CGColor;
        _hoverTip.layer.cornerRadius = 5.0;
        _hoverTip.textColor = [NSColor whiteColor];
        _hoverTip.font = [NSFont monospacedDigitSystemFontOfSize:10.5 weight:NSFontWeightMedium];
        _hoverTip.alignment = NSTextAlignmentCenter;
        _hoverTip.hidden = YES;
        [self addSubview:_hoverTip];
    }
    return self;
}
- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }
- (void)drawRect:(NSRect)dirtyRect {
    CGFloat w = self.bounds.size.width;
    CGFloat h = self.bounds.size.height;
    CGFloat trackH = (_hovered || _dragging) ? 7.0 : 4.0;
    CGFloat y = (h - trackH) * 0.5 - 4.0;
    if (y < 2.0) y = 2.0;
    NSRect bg = NSMakeRect(0, y, w, trackH);
    [[NSColor colorWithWhite:1.0 alpha:0.22] setFill];
    [[NSBezierPath bezierPathWithRoundedRect:bg xRadius:trackH * 0.5 yRadius:trackH * 0.5] fill];

    if (_buffered > 0.001) {
        NSRect br = NSMakeRect(0, y, w * fmin(1.0, fmax(0.0, _buffered)), trackH);
        [[NSColor colorWithWhite:1.0 alpha:0.32] setFill];
        [[NSBezierPath bezierPathWithRoundedRect:br xRadius:trackH * 0.5 yRadius:trackH * 0.5] fill];
    }
    CGFloat px = w * fmin(1.0, fmax(0.0, _progress));
    if (px > 0.5) {
        NSRect fr = NSMakeRect(0, y, px, trackH);
        [_accentColor setFill];
        [[NSBezierPath bezierPathWithRoundedRect:fr xRadius:trackH * 0.5 yRadius:trackH * 0.5] fill];
    }
    if (_hovered || _dragging) {
        CGFloat r = 6.5;
        CGFloat cx = fmin(w - r, fmax(r, px));
        NSRect knob = NSMakeRect(cx - r, y + trackH * 0.5 - r, r * 2.0, r * 2.0);
        [[NSColor whiteColor] setFill];
        [[NSBezierPath bezierPathWithOvalInRect:knob] fill];
    }
}
- (void)updateHoverAt:(NSPoint)pt {
    CGFloat w = fmax(1.0, self.bounds.size.width);
    _hoverFrac = fmin(1.0, fmax(0.0, pt.x / w));
    if (_duration > 0.0) {
        _hoverTip.stringValue = pock_fmt_time(_hoverFrac * _duration);
        CGFloat tw = 48.0;
        CGFloat tx = fmin(w - tw, fmax(0.0, pt.x - tw * 0.5));
        _hoverTip.frame = NSMakeRect(tx, self.bounds.size.height - 18.0, tw, 16.0);
        _hoverTip.hidden = NO;
    }
    [self setNeedsDisplay:YES];
}
- (void)mouseEntered:(NSEvent *)event {
    _hovered = YES;
    [self updateHoverAt:[self convertPoint:event.locationInWindow fromView:nil]];
}
- (void)mouseMoved:(NSEvent *)event {
    [self updateHoverAt:[self convertPoint:event.locationInWindow fromView:nil]];
}
- (void)mouseExited:(NSEvent *)event {
    _hovered = NO;
    if (!_dragging) _hoverTip.hidden = YES;
    [self setNeedsDisplay:YES];
}
- (void)mouseDown:(NSEvent *)event {
    _dragging = YES;
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    [self updateHoverAt:pt];
    _progress = _hoverFrac;
    if (_onScrub) _onScrub(_hoverFrac, NO);
    [self setNeedsDisplay:YES];
}
- (void)mouseDragged:(NSEvent *)event {
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    [self updateHoverAt:pt];
    _progress = _hoverFrac;
    if (_onScrub) _onScrub(_hoverFrac, NO);
    [self setNeedsDisplay:YES];
}
- (void)mouseUp:(NSEvent *)event {
    _dragging = NO;
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    [self updateHoverAt:pt];
    _progress = _hoverFrac;
    if (_onScrub) _onScrub(_hoverFrac, YES);
    if (!_hovered) _hoverTip.hidden = YES;
    [self setNeedsDisplay:YES];
}
@end

// ---- Main Plex-Grade Cinema Player View ----
@interface PockCinemaView : NSView
@property (nonatomic, strong) AVPlayer *player;
@property (nonatomic, strong) AVPlayerLayer *playerLayer;
@property (nonatomic, strong) id timeObserver;
@property (nonatomic, strong) NSView *hudView;
@property (nonatomic, strong) CAGradientLayer *hudGradient;
@property (nonatomic, strong) PockCinemaScrubBar *scrubBar;
@property (nonatomic, strong) NSButton *playBtn;
@property (nonatomic, strong) NSButton *muteBtn;
@property (nonatomic, strong) NSSlider *volSlider;
@property (nonatomic, strong) NSTextField *timeLbl;
@property (nonatomic, strong) NSButton *ccBtn;
@property (nonatomic, strong) NSButton *speedBtn;
@property (nonatomic, strong) NSButton *aspectBtn;
@property (nonatomic, strong) NSButton *statsBtn;
@property (nonatomic, strong) NSButton *fsBtn;
@property (nonatomic, strong) NSView *subPill;
@property (nonatomic, strong) NSTextField *subLabel;
@property (nonatomic, strong) NSView *osdPill;
@property (nonatomic, strong) NSTextField *osdLabel;
@property (nonatomic, strong) NSView *statsCard;
@property (nonatomic, strong) NSTextField *statsText;
@property (nonatomic, strong) NSView *resumePill;
@property (nonatomic, strong) NSView *upNextCard;
@property (nonatomic, strong) NSTextField *upNextLabel;
@property (nonatomic, strong) NSTimer *idleTimer;
@property (nonatomic, strong) NSTimer *osdTimer;
@property (nonatomic, strong) NSTimer *clickTimer;
@property (nonatomic, strong) NSTimer *upNextTimer;
@property (nonatomic, assign) NSInteger upNextSecs;
@property (nonatomic, copy) NSString *nodeId;
@property (nonatomic, copy) NSString *mediaTitle;
@property (nonatomic, copy) NSString *mediaMime;
@property (nonatomic, copy) NSString *nextTitle;
@property (nonatomic, assign) BOOL hasPrev;
@property (nonatomic, assign) BOOL hasNext;
@property (nonatomic, assign) BOOL showRemaining;
@property (nonatomic, assign) BOOL aspectFill;
@property (nonatomic, assign) BOOL hudHidden;
@property (nonatomic, assign) BOOL didAutoResume;
@property (nonatomic, assign) float savedRate;
@property (nonatomic, assign) double lastPersistSec;
@property (nonatomic, strong) NSMutableArray<NSDictionary *> *subTracks; // [{label, cues}]
@property (nonatomic, assign) NSInteger activeSubIdx; // -1 = off
- (void)handleControl:(NSString *)cmd value:(double)val;
- (void)cleanup;
@end

@implementation PockCinemaView

static NSButton *pock_make_hud_btn(NSString *title, id target, SEL action, CGFloat fontSize) {
    NSButton *b = [NSButton buttonWithTitle:title target:target action:action];
    b.bordered = NO;
    b.wantsLayer = YES;
    b.layer.cornerRadius = 6.0;
    b.layer.backgroundColor = [NSColor colorWithWhite:1.0 alpha:0.08].CGColor;
    b.contentTintColor = [NSColor whiteColor];
    b.font = [NSFont systemFontOfSize:fontSize weight:NSFontWeightSemibold];
    return b;
}

- (instancetype)initWithFrame:(NSRect)frame player:(AVPlayer *)player title:(NSString *)title meta:(NSDictionary *)meta token:(NSString *)token {
    if ((self = [super initWithFrame:frame])) {
        self.wantsLayer = YES;
        self.layer.backgroundColor = [NSColor blackColor].CGColor;
        _player = player;
        _mediaTitle = title ?: @"Video";
        _nodeId = [meta[@"node_id"] isKindOfClass:[NSString class]] ? meta[@"node_id"] : _mediaTitle;
        _mediaMime = [meta[@"mime"] isKindOfClass:[NSString class]] ? meta[@"mime"] : @"Direct Stream";
        _hasPrev = [meta[@"has_prev"] boolValue];
        _hasNext = [meta[@"has_next"] boolValue];
        _nextTitle = [meta[@"next_title"] isKindOfClass:[NSString class]] ? meta[@"next_title"] : @"Next video";
        _savedRate = 1.0f;
        _activeSubIdx = -1;
        _subTracks = [NSMutableArray array];
        NSColor *accent = pock_color_from_hex([meta[@"accent"] isKindOfClass:[NSString class]] ? meta[@"accent"] : nil);

        // AI Transcript captions track if available
        NSArray *tr = [meta[@"transcript"] isKindOfClass:[NSArray class]] ? meta[@"transcript"] : nil;
        if (tr.count > 0) {
            [_subTracks addObject:@{@"label": @"AI Captions", @"cues": tr}];
        }

        // Video layer
        _playerLayer = [AVPlayerLayer playerLayerWithPlayer:player];
        _playerLayer.videoGravity = AVLayerVideoGravityResizeAspect;
        _playerLayer.frame = self.bounds;
        [self.layer addSublayer:_playerLayer];

        // Subtitle pill
        _subPill = [[NSView alloc] initWithFrame:NSZeroRect];
        _subPill.wantsLayer = YES;
        _subPill.layer.backgroundColor = [NSColor colorWithRed:0.03 green:0.03 blue:0.05 alpha:0.80].CGColor;
        _subPill.layer.cornerRadius = 8.0;
        _subPill.hidden = YES;
        _subLabel = [NSTextField wrappingLabelWithString:@""];
        _subLabel.alignment = NSTextAlignmentCenter;
        _subLabel.textColor = [NSColor whiteColor];
        _subLabel.font = [NSFont systemFontOfSize:17.0 weight:NSFontWeightMedium];
        [_subPill addSubview:_subLabel];
        [self addSubview:_subPill];

        // Center OSD pill
        _osdPill = [[NSView alloc] initWithFrame:NSZeroRect];
        _osdPill.wantsLayer = YES;
        _osdPill.layer.backgroundColor = [NSColor colorWithRed:0.06 green:0.06 blue:0.09 alpha:0.82].CGColor;
        _osdPill.layer.cornerRadius = 12.0;
        _osdPill.layer.borderWidth = 1.0;
        _osdPill.layer.borderColor = [NSColor colorWithWhite:1.0 alpha:0.14].CGColor;
        _osdPill.alphaValue = 0.0;
        _osdLabel = [NSTextField labelWithString:@""];
        _osdLabel.alignment = NSTextAlignmentCenter;
        _osdLabel.textColor = [NSColor whiteColor];
        _osdLabel.font = [NSFont systemFontOfSize:16.0 weight:NSFontWeightSemibold];
        [_osdPill addSubview:_osdLabel];
        [self addSubview:_osdPill];

        // Playback Info (Stats) card
        _statsCard = [[NSView alloc] initWithFrame:NSZeroRect];
        _statsCard.wantsLayer = YES;
        _statsCard.layer.backgroundColor = [NSColor colorWithRed:0.05 green:0.05 blue:0.08 alpha:0.88].CGColor;
        _statsCard.layer.cornerRadius = 10.0;
        _statsCard.layer.borderWidth = 1.0;
        _statsCard.layer.borderColor = [NSColor colorWithWhite:1.0 alpha:0.14].CGColor;
        _statsCard.hidden = YES;
        _statsText = [NSTextField wrappingLabelWithString:@""];
        _statsText.textColor = [NSColor colorWithWhite:0.9 alpha:1.0];
        _statsText.font = [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular];
        [_statsCard addSubview:_statsText];
        [self addSubview:_statsCard];

        // Up Next card
        _upNextCard = [[NSView alloc] initWithFrame:NSZeroRect];
        _upNextCard.wantsLayer = YES;
        _upNextCard.layer.backgroundColor = [NSColor colorWithRed:0.06 green:0.06 blue:0.10 alpha:0.92].CGColor;
        _upNextCard.layer.cornerRadius = 12.0;
        _upNextCard.layer.borderWidth = 1.0;
        _upNextCard.layer.borderColor = [NSColor colorWithWhite:1.0 alpha:0.16].CGColor;
        _upNextCard.hidden = YES;
        _upNextLabel = [NSTextField wrappingLabelWithString:@""];
        _upNextLabel.textColor = [NSColor whiteColor];
        _upNextLabel.font = [NSFont systemFontOfSize:12.5 weight:NSFontWeightSemibold];
        NSButton *unPlay = pock_make_hud_btn(@"Play Now", self, @selector(onUpNextPlay:), 12.0);
        unPlay.layer.backgroundColor = accent.CGColor;
        unPlay.contentTintColor = [NSColor blackColor];
        unPlay.tag = 901;
        NSButton *unCancel = pock_make_hud_btn(@"Cancel", self, @selector(onUpNextCancel:), 12.0);
        unCancel.tag = 902;
        [_upNextCard addSubview:_upNextLabel];
        [_upNextCard addSubview:unPlay];
        [_upNextCard addSubview:unCancel];
        [self addSubview:_upNextCard];

        // Bottom HUD container
        _hudView = [[NSView alloc] initWithFrame:NSZeroRect];
        _hudView.wantsLayer = YES;
        _hudGradient = [CAGradientLayer layer];
        _hudGradient.colors = @[
            (__bridge id)[NSColor colorWithWhite:0.0 alpha:0.88].CGColor,
            (__bridge id)[NSColor colorWithWhite:0.0 alpha:0.45].CGColor,
            (__bridge id)[NSColor colorWithWhite:0.0 alpha:0.0].CGColor
        ];
        _hudGradient.locations = @[@0.0, @0.6, @1.0];
        [_hudView.layer addSublayer:_hudGradient];

        __weak typeof(self) weakSelf = self;
        _scrubBar = [[PockCinemaScrubBar alloc] initWithFrame:NSZeroRect];
        _scrubBar.accentColor = accent;
        _scrubBar.onScrub = ^(double frac, BOOL finished) {
            __strong typeof(weakSelf) s = weakSelf;
            if (!s || !s.player.currentItem) return;
            double dur = CMTimeGetSeconds(s.player.currentItem.duration);
            if (!isfinite(dur) || dur <= 0.0) return;
            CMTime target = CMTimeMakeWithSeconds(frac * dur, 600);
            [s.player seekToTime:target toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
            if (finished) {
                pock_save_progress(s.nodeId, frac * dur, dur);
                [s wakeHud];
            }
        };
        [_hudView addSubview:_scrubBar];

        _playBtn = pock_make_hud_btn(@"⏸", self, @selector(onPlayBtn:), 14.0);
        NSButton *rewBtn = pock_make_hud_btn(@"↺10", self, @selector(onRewBtn:), 11.5);
        rewBtn.tag = 101;
        NSButton *fwdBtn = pock_make_hud_btn(@"10↻", self, @selector(onFwdBtn:), 11.5);
        fwdBtn.tag = 102;
        [_hudView addSubview:_playBtn];
        [_hudView addSubview:rewBtn];
        [_hudView addSubview:fwdBtn];

        if (_hasPrev) {
            NSButton *pb = pock_make_hud_btn(@"⏮", self, @selector(onPrevBtn:), 12.0);
            pb.tag = 103;
            [_hudView addSubview:pb];
        }
        if (_hasNext) {
            NSButton *nb = pock_make_hud_btn(@"⏭", self, @selector(onNextBtn:), 12.0);
            nb.tag = 104;
            [_hudView addSubview:nb];
        }

        _muteBtn = pock_make_hud_btn(@"🔊", self, @selector(onMuteBtn:), 13.0);
        [_hudView addSubview:_muteBtn];

        _volSlider = [NSSlider sliderWithValue:1.0 minValue:0.0 maxValue:1.0 target:self action:@selector(onVolSlider:)];
        _volSlider.controlSize = NSControlSizeMini;
        [_hudView addSubview:_volSlider];

        _timeLbl = [NSTextField labelWithString:@"0:00 / 0:00"];
        _timeLbl.textColor = [NSColor colorWithWhite:0.9 alpha:1.0];
        _timeLbl.font = [NSFont monospacedDigitSystemFontOfSize:11.5 weight:NSFontWeightMedium];
        NSClickGestureRecognizer *tClick = [[NSClickGestureRecognizer alloc] initWithTarget:self action:@selector(onToggleRemaining:)];
        [_timeLbl addGestureRecognizer:tClick];
        [_hudView addSubview:_timeLbl];

        _ccBtn = pock_make_hud_btn(@"CC", self, @selector(onCCBtn:), 11.5);
        _speedBtn = pock_make_hud_btn(@"1×", self, @selector(onSpeedBtn:), 11.5);
        _aspectBtn = pock_make_hud_btn(@"Fit", self, @selector(onAspectBtn:), 11.5);
        _statsBtn = pock_make_hud_btn(@"ⓘ", self, @selector(onStatsBtn:), 13.0);
        _fsBtn = pock_make_hud_btn(@"⛶", self, @selector(onFsBtn:), 13.5);
        [_hudView addSubview:_ccBtn];
        [_hudView addSubview:_speedBtn];
        [_hudView addSubview:_aspectBtn];
        [_hudView addSubview:_statsBtn];
        [_hudView addSubview:_fsBtn];

        [self addSubview:_hudView];

        // Tracking area for auto-hide HUD
        NSTrackingArea *ta = [[NSTrackingArea alloc] initWithRect:NSZeroRect
            options:(NSTrackingMouseMoved | NSTrackingMouseEnteredAndExited | NSTrackingActiveInKeyWindow | NSTrackingInVisibleRect)
            owner:self userInfo:nil];
        [self addTrackingArea:ta];

        // Fetch sibling .srt / .vtt subtitles in background
        NSArray *subs = [meta[@"subtitles"] isKindOfClass:[NSArray class]] ? meta[@"subtitles"] : nil;
        for (NSDictionary *sub in subs) {
            NSString *surl = sub[@"url"];
            NSString *slbl = sub[@"label"] ?: @"Subtitles";
            if (![surl isKindOfClass:[NSString class]] || surl.length == 0) continue;
            NSURL *u = [NSURL URLWithString:surl];
            if (!u) continue;
            NSMutableURLRequest *req = [NSMutableURLRequest requestWithURL:u];
            [req setValue:@"1" forHTTPHeaderField:@"X-Drive-Request"];
            if (token && token.length > 0) {
                [req setValue:[NSString stringWithFormat:@"Bearer %@", token] forHTTPHeaderField:@"Authorization"];
            }
            [[[NSURLSession sharedSession] dataTaskWithRequest:req completionHandler:^(NSData *data, NSURLResponse *resp, NSError *err) {
                if (!data || err) return;
                NSString *txt = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
                NSArray *cues = pock_parse_subtitles(txt);
                if (cues.count == 0) return;
                dispatch_async(dispatch_get_main_queue(), ^{
                    __strong typeof(weakSelf) s = weakSelf;
                    if (!s) return;
                    [s.subTracks insertObject:@{@"label": slbl, @"cues": cues} atIndex:0];
                });
            }] resume];
        }

        // Periodic playback observer (0.2s)
        _timeObserver = [player addPeriodicTimeObserverForInterval:CMTimeMakeWithSeconds(0.2, 600)
            queue:dispatch_get_main_queue()
            usingBlock:^(CMTime t) {
                __strong typeof(weakSelf) s = weakSelf;
                if (s) [s syncPlaybackUI];
            }];

        [[NSNotificationCenter defaultCenter] addObserver:self
            selector:@selector(onItemEnded:)
            name:AVPlayerItemDidPlayToEndTimeNotification
            object:player.currentItem];

        [self layoutSubviewsNow];
        [self wakeHud];
    }
    return self;
}

- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }
- (BOOL)acceptsFirstResponder { return YES; }

- (void)layout {
    [super layout];
    [self layoutSubviewsNow];
}

- (void)layoutSubviewsNow {
    CGFloat w = self.bounds.size.width;
    CGFloat h = self.bounds.size.height;
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    _playerLayer.frame = self.bounds;
    CGFloat hudH = 88.0;
    _hudView.frame = NSMakeRect(0, 0, w, hudH);
    _hudGradient.frame = _hudView.bounds;
    [CATransaction commit];

    _scrubBar.frame = NSMakeRect(16, 46, fmax(40, w - 32), 30);

    // Left controls
    CGFloat lx = 16;
    CGFloat cy = 10;
    _playBtn.frame = NSMakeRect(lx, cy, 34, 28); lx += 38;
    NSView *rew = [_hudView viewWithTag:101];
    NSView *fwd = [_hudView viewWithTag:102];
    rew.frame = NSMakeRect(lx, cy, 36, 28); lx += 40;
    fwd.frame = NSMakeRect(lx, cy, 36, 28); lx += 40;
    NSView *pb = [_hudView viewWithTag:103];
    if (pb) { pb.frame = NSMakeRect(lx, cy, 30, 28); lx += 34; }
    NSView *nb = [_hudView viewWithTag:104];
    if (nb) { nb.frame = NSMakeRect(lx, cy, 30, 28); lx += 34; }
    _muteBtn.frame = NSMakeRect(lx, cy, 30, 28); lx += 34;
    _volSlider.frame = NSMakeRect(lx, cy + 6, 68, 16); lx += 76;
    _timeLbl.frame = NSMakeRect(lx, cy + 5, 130, 18);

    // Right controls
    CGFloat rx = w - 16;
    _fsBtn.frame = NSMakeRect(rx - 32, cy, 32, 28); rx -= 36;
    _statsBtn.frame = NSMakeRect(rx - 30, cy, 30, 28); rx -= 34;
    _aspectBtn.frame = NSMakeRect(rx - 40, cy, 40, 28); rx -= 44;
    _speedBtn.frame = NSMakeRect(rx - 42, cy, 42, 28); rx -= 46;
    _ccBtn.frame = NSMakeRect(rx - 36, cy, 36, 28);

    // OSD centered
    CGFloat osdW = 190, osdH = 44;
    _osdPill.frame = NSMakeRect((w - osdW) * 0.5, (h - osdH) * 0.5, osdW, osdH);
    _osdLabel.frame = NSMakeRect(10, 10, osdW - 20, 24);

    // Stats card top-left
    CGFloat sw = fmin(330, w - 32);
    _statsCard.frame = NSMakeRect(16, h - 168, sw, 152);
    _statsText.frame = NSMakeRect(12, 10, sw - 24, 132);

    // Up Next bottom-right
    CGFloat uw = fmin(300, w - 32);
    _upNextCard.frame = NSMakeRect(w - uw - 18, 96, uw, 96);
    _upNextLabel.frame = NSMakeRect(14, 48, uw - 28, 38);
    NSView *unPlay = [_upNextCard viewWithTag:901];
    NSView *unCancel = [_upNextCard viewWithTag:902];
    unPlay.frame = NSMakeRect(14, 12, (uw - 36) * 0.5, 28);
    unCancel.frame = NSMakeRect(14 + (uw - 36) * 0.5 + 8, 12, (uw - 36) * 0.5, 28);

    // Resume pill top-left
    if (_resumePill) {
        _resumePill.frame = NSMakeRect(16, h - 52, 260, 36);
    }

    [self layoutSubtitlePill];
}

- (void)layoutSubtitlePill {
    if (_subPill.hidden) return;
    CGFloat w = self.bounds.size.width;
    CGFloat maxW = fmin(w * 0.82, 760.0);
    NSSize sz = [_subLabel sizeThatFits:NSMakeSize(maxW - 28, 120)];
    CGFloat pw = fmin(maxW, sz.width + 28);
    CGFloat ph = sz.height + 14;
    CGFloat bottom = _hudHidden ? 26.0 : 94.0;
    _subPill.frame = NSMakeRect((w - pw) * 0.5, bottom, pw, ph);
    _subLabel.frame = NSMakeRect(14, 7, pw - 28, ph - 14);
}

- (void)showOsd:(NSString *)msg {
    _osdLabel.stringValue = msg;
    [_osdTimer invalidate];
    [NSAnimationContext runAnimationGroup:^(NSAnimationContext *ctx) {
        ctx.duration = 0.14;
        self.osdPill.animator.alphaValue = 1.0;
    }];
    __weak typeof(self) weakSelf = self;
    _osdTimer = [NSTimer scheduledTimerWithTimeInterval:0.8 repeats:NO block:^(NSTimer * _Nonnull t) {
        [NSAnimationContext runAnimationGroup:^(NSAnimationContext *ctx) {
            ctx.duration = 0.22;
            weakSelf.osdPill.animator.alphaValue = 0.0;
        }];
    }];
}

- (void)wakeHud {
    _hudHidden = NO;
    [_idleTimer invalidate];
    [NSAnimationContext runAnimationGroup:^(NSAnimationContext *ctx) {
        ctx.duration = 0.16;
        self.hudView.animator.alphaValue = 1.0;
    }];
    [self layoutSubtitlePill];
    if (_player.rate > 0.01 && !_scrubBar.dragging) {
        __weak typeof(self) weakSelf = self;
        _idleTimer = [NSTimer scheduledTimerWithTimeInterval:2.6 repeats:NO block:^(NSTimer * _Nonnull t) {
            __strong typeof(weakSelf) s = weakSelf;
            if (!s || s.player.rate <= 0.01 || s.scrubBar.dragging) return;
            NSPoint mp = [s convertPoint:s.window.mouseLocationOutsideOfEventStream fromView:nil];
            if (NSPointInRect(mp, s.hudView.frame)) return;
            s.hudHidden = YES;
            [NSAnimationContext runAnimationGroup:^(NSAnimationContext *ctx) {
                ctx.duration = 0.25;
                s.hudView.animator.alphaValue = 0.0;
            }];
            [s layoutSubtitlePill];
        }];
    }
}

- (void)syncPlaybackUI {
    AVPlayerItem *item = _player.currentItem;
    if (!item) return;
    double cur = CMTimeGetSeconds(_player.currentTime);
    double dur = CMTimeGetSeconds(item.duration);
    if (!isfinite(cur)) cur = 0.0;
    BOOL playing = _player.rate > 0.01;
    _playBtn.title = playing ? @"⏸" : @"▶";
    _muteBtn.title = (_player.muted || _player.volume <= 0.01) ? @"🔇" : @"🔊";
    _volSlider.doubleValue = _player.muted ? 0.0 : _player.volume;

    if (isfinite(dur) && dur > 0.0) {
        // Plex Auto-Resume on first valid duration
        if (!_didAutoResume) {
            _didAutoResume = YES;
            NSDictionary *saved = pock_load_progress_map()[_nodeId];
            double st = [saved[@"t"] doubleValue];
            if (st > 8.0 && st < dur * 0.94) {
                [_player seekToTime:CMTimeMakeWithSeconds(st, 600) toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
                [self showResumeBannerAt:st];
            }
        }
        _scrubBar.duration = dur;
        if (!_scrubBar.dragging) _scrubBar.progress = cur / dur;
        double bufEnd = 0.0;
        for (NSValue *v in item.loadedTimeRanges) {
            CMTimeRange r = v.CMTimeRangeValue;
            double rs = CMTimeGetSeconds(r.start);
            double re = rs + CMTimeGetSeconds(r.duration);
            if (rs <= cur + 0.5 && re > bufEnd) bufEnd = re;
        }
        _scrubBar.buffered = bufEnd / dur;
        [_scrubBar setNeedsDisplay:YES];
        _timeLbl.stringValue = _showRemaining
            ? [NSString stringWithFormat:@"%@ / -%@", pock_fmt_time(cur), pock_fmt_time(fmax(0, dur - cur))]
            : [NSString stringWithFormat:@"%@ / %@", pock_fmt_time(cur), pock_fmt_time(dur)];

        if (fabs(cur - _lastPersistSec) >= 3.0) {
            _lastPersistSec = cur;
            pock_save_progress(_nodeId, cur, dur);
        }
    }

    // Active subtitle cue
    if (_activeSubIdx >= 0 && _activeSubIdx < (NSInteger)_subTracks.count) {
        NSArray *cues = _subTracks[_activeSubIdx][@"cues"];
        NSString *found = nil;
        for (NSDictionary *c in cues) {
            double cs = [c[@"start"] doubleValue];
            double ce = [c[@"end"] doubleValue];
            if (cur >= cs && cur <= ce) {
                found = c[@"text"];
                break;
            }
        }
        if (found && found.length > 0) {
            _subLabel.stringValue = found;
            _subPill.hidden = NO;
            [self layoutSubtitlePill];
        } else {
            _subPill.hidden = YES;
        }
    } else {
        _subPill.hidden = YES;
    }

    if (!_statsCard.hidden) {
        CGSize nat = item.presentationSize;
        double bufAhead = 0.0;
        for (NSValue *v in item.loadedTimeRanges) {
            CMTimeRange r = v.CMTimeRangeValue;
            double rs = CMTimeGetSeconds(r.start);
            double re = rs + CMTimeGetSeconds(r.duration);
            if (rs <= cur + 0.5 && re > cur) bufAhead = fmax(bufAhead, re - cur);
        }
        _statsText.stringValue = [NSString stringWithFormat:
            @"PLAYBACK INFO · DIRECT PLAY\n"
            @"Title:   %@\n"
            @"Video:   %.0f × %.0f\n"
            @"Format:  %@\n"
            @"Buffer:  %.1fs ahead  ·  Speed: %.2g×\n\n"
            @"Space/K Play · ←/→ ±5s · J/L ±10s\n"
            @"↑/↓ Vol · F Full · M Mute · C CC · [ ] Speed",
            _mediaTitle, nat.width, nat.height, _mediaMime, bufAhead, _savedRate];
    }
}

- (void)showResumeBannerAt:(double)sec {
    [_resumePill removeFromSuperview];
    NSView *pill = [[NSView alloc] initWithFrame:NSMakeRect(16, self.bounds.size.height - 52, 260, 36)];
    pill.wantsLayer = YES;
    pill.layer.backgroundColor = [NSColor colorWithRed:0.06 green:0.06 blue:0.09 alpha:0.88].CGColor;
    pill.layer.cornerRadius = 9.0;
    pill.layer.borderWidth = 1.0;
    pill.layer.borderColor = [NSColor colorWithWhite:1.0 alpha:0.15].CGColor;
    NSTextField *lbl = [NSTextField labelWithString:[NSString stringWithFormat:@"Resumed from %@", pock_fmt_time(sec)]];
    lbl.textColor = [NSColor whiteColor];
    lbl.font = [NSFont systemFontOfSize:12.0 weight:NSFontWeightMedium];
    lbl.frame = NSMakeRect(12, 9, 150, 18);
    NSButton *so = pock_make_hud_btn(@"Start Over", self, @selector(onStartOver:), 11.5);
    so.frame = NSMakeRect(168, 5, 82, 26);
    [pill addSubview:lbl];
    [pill addSubview:so];
    [self addSubview:pill];
    _resumePill = pill;
    __weak typeof(self) weakSelf = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(6.5 * NSEC_PER_SEC)), dispatch_get_main_queue(), ^{
        if (weakSelf.resumePill == pill) {
            [pill removeFromSuperview];
            weakSelf.resumePill = nil;
        }
    });
}

- (void)onStartOver:(id)sender {
    [_resumePill removeFromSuperview];
    _resumePill = nil;
    [_player seekToTime:kCMTimeZero toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
    _player.rate = _savedRate;
    [self showOsd:@"Started from 0:00"];
}

- (void)onItemEnded:(NSNotification *)n {
    double dur = CMTimeGetSeconds(_player.currentItem.duration);
    pock_save_progress(_nodeId, dur, dur);
    [self wakeHud];
    if (_hasNext) {
        _upNextSecs = 5;
        _upNextLabel.stringValue = [NSString stringWithFormat:@"UP NEXT · %lds\n%@", (long)_upNextSecs, _nextTitle];
        _upNextCard.hidden = NO;
        [_upNextTimer invalidate];
        __weak typeof(self) weakSelf = self;
        _upNextTimer = [NSTimer scheduledTimerWithTimeInterval:1.0 repeats:YES block:^(NSTimer * _Nonnull t) {
            __strong typeof(weakSelf) s = weakSelf;
            if (!s) { [t invalidate]; return; }
            s.upNextSecs--;
            if (s.upNextSecs <= 0) {
                [t invalidate];
                s.upNextCard.hidden = YES;
                gPortalPendingAction = 1;
            } else {
                s.upNextLabel.stringValue = [NSString stringWithFormat:@"UP NEXT · %lds\n%@", (long)s.upNextSecs, s.nextTitle];
            }
        }];
    }
}

- (void)onUpNextPlay:(id)sender { [_upNextTimer invalidate]; _upNextCard.hidden = YES; gPortalPendingAction = 1; }
- (void)onUpNextCancel:(id)sender { [_upNextTimer invalidate]; _upNextCard.hidden = YES; }
- (void)onPlayBtn:(id)sender { [self handleControl:@"toggle_play" value:0]; }
- (void)onRewBtn:(id)sender { [self handleControl:@"seek_delta" value:-10]; }
- (void)onFwdBtn:(id)sender { [self handleControl:@"seek_delta" value:10]; }
- (void)onPrevBtn:(id)sender { gPortalPendingAction = 2; }
- (void)onNextBtn:(id)sender { gPortalPendingAction = 1; }
- (void)onMuteBtn:(id)sender { [self handleControl:@"toggle_mute" value:0]; }
- (void)onVolSlider:(NSSlider *)sender {
    _player.muted = NO;
    _player.volume = (float)sender.doubleValue;
    [self syncPlaybackUI];
}
- (void)onToggleRemaining:(id)sender { _showRemaining = !_showRemaining; [self syncPlaybackUI]; }
- (void)onCCBtn:(id)sender { [self handleControl:@"toggle_captions" value:0]; }
- (void)onSpeedBtn:(id)sender {
    float rates[] = {0.5f, 0.75f, 1.0f, 1.25f, 1.5f, 1.75f, 2.0f};
    int nextIdx = 2;
    for (int i = 0; i < 7; i++) {
        if (fabsf(_savedRate - rates[i]) < 0.05f) { nextIdx = (i + 1) % 7; break; }
    }
    _savedRate = rates[nextIdx];
    if (_player.rate > 0.01) _player.rate = _savedRate;
    _speedBtn.title = [NSString stringWithFormat:@"%.2g×", _savedRate];
    [self showOsd:[NSString stringWithFormat:@"Speed %.2g×", _savedRate]];
}
- (void)onAspectBtn:(id)sender {
    _aspectFill = !_aspectFill;
    _playerLayer.videoGravity = _aspectFill ? AVLayerVideoGravityResizeAspectFill : AVLayerVideoGravityResizeAspect;
    _aspectBtn.title = _aspectFill ? @"Fill" : @"Fit";
    [self showOsd:_aspectFill ? @"Aspect: Fill" : @"Aspect: Fit"];
}
- (void)onStatsBtn:(id)sender { [self handleControl:@"toggle_stats" value:0]; }
- (void)onFsBtn:(id)sender { [self handleControl:@"toggle_fullscreen" value:0]; }

- (void)handleControl:(NSString *)cmd value:(double)val {
    [self wakeHud];
    if ([cmd isEqualToString:@"toggle_play"]) {
        if (_player.rate > 0.01) {
            [_player pause];
            double cur = CMTimeGetSeconds(_player.currentTime);
            double dur = CMTimeGetSeconds(_player.currentItem.duration);
            pock_save_progress(_nodeId, cur, dur);
            [self showOsd:@"⏸  Paused"];
        } else {
            _player.rate = _savedRate;
            [self showOsd:@"▶  Play"];
        }
    } else if ([cmd isEqualToString:@"seek_abs"]) {
        CMTime t = CMTimeMakeWithSeconds(fmax(0.0, val), 600);
        [_player seekToTime:t toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
        _player.rate = _savedRate;
    } else if ([cmd isEqualToString:@"seek_delta"]) {
        double cur = CMTimeGetSeconds(_player.currentTime);
        double dur = CMTimeGetSeconds(_player.currentItem.duration);
        double next = fmax(0.0, cur + val);
        if (isfinite(dur) && dur > 0) next = fmin(dur, next);
        [_player seekToTime:CMTimeMakeWithSeconds(next, 600) toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
        [self showOsd:val >= 0 ? [NSString stringWithFormat:@"+%.0fs ↻", val] : [NSString stringWithFormat:@"↺ %.0fs", val]];
    } else if ([cmd isEqualToString:@"seek_percent"]) {
        double dur = CMTimeGetSeconds(_player.currentItem.duration);
        if (isfinite(dur) && dur > 0) {
            double target = fmin(0.99, fmax(0.0, val)) * dur;
            [_player seekToTime:CMTimeMakeWithSeconds(target, 600) toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
            [self showOsd:[NSString stringWithFormat:@"%.0f%% · %@", val * 100.0, pock_fmt_time(target)]];
        }
    } else if ([cmd isEqualToString:@"frame_step"]) {
        [_player pause];
        [_player.currentItem stepByCount:(val >= 0 ? 1 : -1)];
        [self showOsd:val >= 0 ? @"Frame +1" : @"Frame -1"];
    } else if ([cmd isEqualToString:@"volume_delta"]) {
        _player.muted = NO;
        _player.volume = fminf(1.0f, fmaxf(0.0f, _player.volume + (float)val));
        [self showOsd:[NSString stringWithFormat:@"🔊 %.0f%%", _player.volume * 100.0]];
    } else if ([cmd isEqualToString:@"toggle_mute"]) {
        _player.muted = !_player.muted;
        [self showOsd:_player.muted ? @"🔇 Muted" : [NSString stringWithFormat:@"🔊 %.0f%%", _player.volume * 100.0]];
    } else if ([cmd isEqualToString:@"rate_delta"]) {
        _savedRate = fminf(3.0f, fmaxf(0.25f, roundf((_savedRate + (float)val) * 4.0f) / 4.0f));
        if (_player.rate > 0.01) _player.rate = _savedRate;
        _speedBtn.title = [NSString stringWithFormat:@"%.2g×", _savedRate];
        [self showOsd:[NSString stringWithFormat:@"Speed %.2g×", _savedRate]];
    } else if ([cmd isEqualToString:@"toggle_fullscreen"]) {
        [self.window toggleFullScreen:nil];
    } else if ([cmd isEqualToString:@"toggle_captions"]) {
        if (_subTracks.count == 0) {
            [self showOsd:@"No subtitles found"];
        } else {
            _activeSubIdx = (_activeSubIdx + 1);
            if (_activeSubIdx >= (NSInteger)_subTracks.count) _activeSubIdx = -1;
            if (_activeSubIdx < 0) {
                _ccBtn.layer.backgroundColor = [NSColor colorWithWhite:1.0 alpha:0.08].CGColor;
                [self showOsd:@"Subtitles Off"];
            } else {
                _ccBtn.layer.backgroundColor = [NSColor colorWithRed:0.22 green:0.74 blue:0.97 alpha:0.35].CGColor;
                [self showOsd:[NSString stringWithFormat:@"CC: %@", _subTracks[_activeSubIdx][@"label"]]];
            }
        }
    } else if ([cmd isEqualToString:@"toggle_stats"]) {
        _statsCard.hidden = !_statsCard.hidden;
    }
    [self syncPlaybackUI];
}

// Mouse / Scroll / Keyboard handled DIRECTLY here — zero interception by GPUI!
- (void)mouseMoved:(NSEvent *)event { [self wakeHud]; }
- (void)mouseEntered:(NSEvent *)event { [self wakeHud]; }
- (void)mouseDown:(NSEvent *)event {
    [self.window makeFirstResponder:self];
    NSPoint pt = [self convertPoint:event.locationInWindow fromView:nil];
    if (NSPointInRect(pt, _hudView.frame)) return;
    if (event.clickCount == 2) {
        [_clickTimer invalidate];
        [self handleControl:@"toggle_fullscreen" value:0];
        return;
    }
    [_clickTimer invalidate];
    __weak typeof(self) weakSelf = self;
    _clickTimer = [NSTimer scheduledTimerWithTimeInterval:0.18 repeats:NO block:^(NSTimer * _Nonnull t) {
        [weakSelf handleControl:@"toggle_play" value:0];
    }];
}
- (void)scrollWheel:(NSEvent *)event {
    if (fabs(event.scrollingDeltaY) > 0.2) {
        [self handleControl:@"volume_delta" value:(event.scrollingDeltaY > 0 ? 0.04 : -0.04)];
    }
}
- (void)keyDown:(NSEvent *)event {
    NSString *ch = event.charactersIgnoringModifiers.lowercaseString ?: @"";
    unsigned short kc = event.keyCode;
    BOOL shift = (event.modifierFlags & NSEventModifierFlagShift) != 0;
    if (kc == 53) { // Escape
        if (self.window.styleMask & NSWindowStyleMaskFullScreen) {
            [self.window toggleFullScreen:nil];
        } else {
            gPortalPendingAction = 3;
        }
        return;
    }
    if ([ch isEqualToString:@" "] || [ch isEqualToString:@"k"]) { [self handleControl:@"toggle_play" value:0]; return; }
    if (kc == 123) { if (shift && _hasPrev) { gPortalPendingAction = 2; } else { [self handleControl:@"seek_delta" value:-5]; } return; }
    if (kc == 124) { if (shift && _hasNext) { gPortalPendingAction = 1; } else { [self handleControl:@"seek_delta" value:5]; } return; }
    if ([ch isEqualToString:@"j"]) { [self handleControl:@"seek_delta" value:-10]; return; }
    if ([ch isEqualToString:@"l"]) { [self handleControl:@"seek_delta" value:10]; return; }
    if (kc == 126) { [self handleControl:@"volume_delta" value:0.05]; return; }
    if (kc == 125) { [self handleControl:@"volume_delta" value:-0.05]; return; }
    if ([ch isEqualToString:@"m"]) { [self handleControl:@"toggle_mute" value:0]; return; }
    if ([ch isEqualToString:@"f"]) { [self handleControl:@"toggle_fullscreen" value:0]; return; }
    if ([ch isEqualToString:@"c"]) { [self handleControl:@"toggle_captions" value:0]; return; }
    if ([ch isEqualToString:@"i"]) { [self handleControl:@"toggle_stats" value:0]; return; }
    if ([ch isEqualToString:@"["] || [ch isEqualToString:@"<"]) { [self handleControl:@"rate_delta" value:-0.25]; return; }
    if ([ch isEqualToString:@"]"] || [ch isEqualToString:@">"]) { [self handleControl:@"rate_delta" value:0.25]; return; }
    if ([ch isEqualToString:@","]) { [self handleControl:@"frame_step" value:-1]; return; }
    if ([ch isEqualToString:@"."]) { [self handleControl:@"frame_step" value:1]; return; }
    if ([ch isEqualToString:@"n"] && shift && _hasNext) { gPortalPendingAction = 1; return; }
    if ([ch isEqualToString:@"p"] && shift && _hasPrev) { gPortalPendingAction = 2; return; }
    if (ch.length == 1 && [ch characterAtIndex:0] >= '0' && [ch characterAtIndex:0] <= '9') {
        double pct = ([ch characterAtIndex:0] - '0') / 10.0;
        [self handleControl:@"seek_percent" value:pct];
        return;
    }
    [super keyDown:event];
}

- (void)cleanup {
    if (_player && _player.currentItem) {
        double cur = CMTimeGetSeconds(_player.currentTime);
        double dur = CMTimeGetSeconds(_player.currentItem.duration);
        pock_save_progress(_nodeId, cur, dur);
    }
    [_idleTimer invalidate]; _idleTimer = nil;
    [_osdTimer invalidate]; _osdTimer = nil;
    [_clickTimer invalidate]; _clickTimer = nil;
    [_upNextTimer invalidate]; _upNextTimer = nil;
    [[NSNotificationCenter defaultCenter] removeObserver:self];
    if (_timeObserver && _player) {
        [_player removeTimeObserver:_timeObserver];
        _timeObserver = nil;
    }
}
@end

static NSView *gPortalContainer = nil;
static AVPlayer *gPortalPlayer = nil;
static AVPlayerView *gPortalPlayerView = nil;
static PockCinemaView *gPortalCinemaView = nil;
static NSURLSessionDataTask *gPortalFetchTask = nil;
static NSString *gPortalKind = nil;
static NSString *gPortalUrl = nil;
static uint64_t gPortalGen = 0;

static NSWindow *pock_find_host_window(void) {
    NSWindow *win = [NSApp keyWindow];
    if (win && win.contentView) return win;
    win = [NSApp mainWindow];
    if (win && win.contentView) return win;
    for (NSWindow *w in [NSApp windows]) {
        if (w.isVisible && w.contentView) return w;
    }
    return [[NSApp windows] firstObject];
}

static void pock_portal_unmount_main(void) {
    gPortalGen++;
    if (gPortalFetchTask) {
        [gPortalFetchTask cancel];
        gPortalFetchTask = nil;
    }
    if (gPortalCinemaView) {
        [gPortalCinemaView cleanup];
        gPortalCinemaView = nil;
    }
    if (gPortalPlayer) {
        [gPortalPlayer pause];
        [gPortalPlayer replaceCurrentItemWithPlayerItem:nil];
        gPortalPlayer = nil;
    }
    if (gPortalPlayerView) {
        gPortalPlayerView.player = nil;
        gPortalPlayerView = nil;
    }
    if (gPortalContainer) {
        [gPortalContainer removeFromSuperview];
        gPortalContainer = nil;
    }
    gPortalKind = nil;
    gPortalUrl = nil;
}

static NSRect pock_portal_frame_for_view(NSView *cv, float left, float top, float width, float height) {
    CGFloat cvH = cv.bounds.size.height;
    CGFloat y = [cv isFlipped] ? (CGFloat)top : (cvH - (CGFloat)top - (CGFloat)height);
    return NSMakeRect((CGFloat)left, y, (CGFloat)width, (CGFloat)height);
}

static NSMutableURLRequest *pock_authed_request(NSURL *url, NSString *token) {
    NSMutableURLRequest *req = [NSMutableURLRequest requestWithURL:url];
    [req setValue:@"1" forHTTPHeaderField:@"X-Drive-Request"];
    if (token && token.length > 0) {
        [req setValue:[NSString stringWithFormat:@"Bearer %@", token] forHTTPHeaderField:@"Authorization"];
    }
    return req;
}

static NSTextField *pock_make_status_label(NSString *text, NSRect bounds) {
    NSTextField *lbl = [NSTextField labelWithString:text];
    lbl.alignment = NSTextAlignmentCenter;
    lbl.textColor = [NSColor colorWithWhite:0.65 alpha:1.0];
    lbl.font = [NSFont monospacedSystemFontOfSize:12.0 weight:NSFontWeightRegular];
    lbl.frame = NSMakeRect(16, (bounds.size.height - 24) * 0.5, bounds.size.width - 32, 24);
    lbl.autoresizingMask = NSViewWidthSizable | NSViewMinYMargin | NSViewMaxYMargin;
    return lbl;
}

void pock_portal_mount_ex(
    const char *kind_c,
    const char *url_c,
    const char *token_c,
    const char *title_c,
    const char *meta_json_c,
    float left, float top, float width, float height
) {
    NSString *kind = kind_c ? [NSString stringWithUTF8String:kind_c] : @"";
    NSString *urlStr = url_c ? [NSString stringWithUTF8String:url_c] : @"";
    NSString *token = token_c ? [NSString stringWithUTF8String:token_c] : @"";
    NSString *title = title_c ? [NSString stringWithUTF8String:title_c] : @"";
    NSString *metaStr = meta_json_c ? [NSString stringWithUTF8String:meta_json_c] : @"{}";

    dispatch_block_t work = ^{
        NSWindow *win = pock_find_host_window();
        if (!win || !win.contentView) return;
        NSView *cv = win.contentView;
        NSRect targetFrame = pock_portal_frame_for_view(cv, left, top, width, height);

        if (gPortalContainer && gPortalKind && gPortalUrl &&
            [gPortalKind isEqualToString:kind] && [gPortalUrl isEqualToString:urlStr]) {
            if (gPortalContainer.superview != cv) {
                [gPortalContainer removeFromSuperview];
                [cv addSubview:gPortalContainer positioned:NSWindowAbove relativeTo:nil];
            }
            NSRect cur = gPortalContainer.frame;
            if (fabs(cur.origin.x - targetFrame.origin.x) > 0.5 ||
                fabs(cur.origin.y - targetFrame.origin.y) > 0.5 ||
                fabs(cur.size.width - targetFrame.size.width) > 0.5 ||
                fabs(cur.size.height - targetFrame.size.height) > 0.5) {
                gPortalContainer.frame = targetFrame;
                if (gPortalCinemaView) [gPortalCinemaView layoutSubviewsNow];
            }
            return;
        }

        pock_portal_unmount_main();
        uint64_t myGen = ++gPortalGen;
        NSURL *nsUrl = [NSURL URLWithString:urlStr];
        if (!nsUrl) return;

        NSDictionary *meta = @{};
        NSData *md = [metaStr dataUsingEncoding:NSUTF8StringEncoding];
        if (md) {
            id parsed = [NSJSONSerialization JSONObjectWithData:md options:0 error:nil];
            if ([parsed isKindOfClass:[NSDictionary class]]) meta = parsed;
        }

        NSView *container = [[NSView alloc] initWithFrame:targetFrame];
        container.wantsLayer = YES;
        container.layer.backgroundColor = [NSColor colorWithRed:0.04 green:0.04 blue:0.05 alpha:1.0].CGColor;
        container.layer.cornerRadius = 8.0;
        container.layer.masksToBounds = YES;
        [cv addSubview:container positioned:NSWindowAbove relativeTo:nil];

        gPortalContainer = container;
        gPortalKind = [kind copy];
        gPortalUrl = [urlStr copy];

        if ([kind isEqualToString:@"video"]) {
            NSMutableDictionary *headers = [NSMutableDictionary dictionary];
            headers[@"X-Drive-Request"] = @"1";
            if (token.length > 0) {
                headers[@"Authorization"] = [NSString stringWithFormat:@"Bearer %@", token];
            }
            AVURLAsset *asset = [AVURLAsset URLAssetWithURL:nsUrl
                                                    options:@{@"AVURLAssetHTTPHeaderFieldsKey": headers}];
            AVPlayerItem *item = [AVPlayerItem playerItemWithAsset:asset];
            AVPlayer *player = [AVPlayer playerWithPlayerItem:item];

            PockCinemaView *cinema = [[PockCinemaView alloc] initWithFrame:container.bounds
                                                                    player:player
                                                                     title:title
                                                                      meta:meta
                                                                     token:token];
            cinema.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
            [container addSubview:cinema];

            gPortalPlayer = player;
            gPortalCinemaView = cinema;
            [player play];
            [win makeFirstResponder:cinema];
        } else if ([kind isEqualToString:@"audio"]) {
            NSMutableDictionary *headers = [NSMutableDictionary dictionary];
            headers[@"X-Drive-Request"] = @"1";
            if (token.length > 0) {
                headers[@"Authorization"] = [NSString stringWithFormat:@"Bearer %@", token];
            }
            AVURLAsset *asset = [AVURLAsset URLAssetWithURL:nsUrl
                                                    options:@{@"AVURLAssetHTTPHeaderFieldsKey": headers}];
            AVPlayerItem *item = [AVPlayerItem playerItemWithAsset:asset];
            AVPlayer *player = [AVPlayer playerWithPlayerItem:item];

            AVPlayerView *pv = [[AVPlayerView alloc] initWithFrame:container.bounds];
            pv.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
            pv.controlsStyle = AVPlayerViewControlsStyleInline;
            pv.player = player;
            [container addSubview:pv];

            if (title.length > 0) {
                NSTextField *lbl = pock_make_status_label([NSString stringWithFormat:@"♪  %@", title], container.bounds);
                lbl.textColor = [NSColor colorWithWhite:0.88 alpha:1.0];
                lbl.font = [NSFont systemFontOfSize:15.0 weight:NSFontWeightMedium];
                [container addSubview:lbl];
            }
            gPortalPlayer = player;
            gPortalPlayerView = pv;
            [player play];
        } else if ([kind isEqualToString:@"image"]) {
            NSTextField *loading = pock_make_status_label(@"Loading full-resolution image...", container.bounds);
            [container addSubview:loading];

            NSMutableURLRequest *req = pock_authed_request(nsUrl, token);
            gPortalFetchTask = [[NSURLSession sharedSession] dataTaskWithRequest:req completionHandler:^(NSData *data, NSURLResponse *resp, NSError *err) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    if (gPortalGen != myGen || gPortalContainer != container) return;
                    [loading removeFromSuperview];
                    NSImage *img = (data && !err) ? [[NSImage alloc] initWithData:data] : nil;
                    if (!img) {
                        [container addSubview:pock_make_status_label(@"Could not decode image preview — use Download above.", container.bounds)];
                        return;
                    }
                    NSImageView *iv = [[NSImageView alloc] initWithFrame:container.bounds];
                    iv.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
                    iv.imageScaling = NSImageScaleProportionallyUpOrDown;
                    iv.imageAlignment = NSImageAlignCenter;
                    iv.animates = YES;
                    iv.image = img;
                    [container addSubview:iv];
                });
            }];
            [gPortalFetchTask resume];
        } else if ([kind isEqualToString:@"pdf"]) {
            NSTextField *loading = pock_make_status_label(@"Loading PDF document...", container.bounds);
            [container addSubview:loading];

            NSMutableURLRequest *req = pock_authed_request(nsUrl, token);
            gPortalFetchTask = [[NSURLSession sharedSession] dataTaskWithRequest:req completionHandler:^(NSData *data, NSURLResponse *resp, NSError *err) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    if (gPortalGen != myGen || gPortalContainer != container) return;
                    [loading removeFromSuperview];
                    PDFDocument *doc = (data && !err) ? [[PDFDocument alloc] initWithData:data] : nil;
                    if (!doc) {
                        [container addSubview:pock_make_status_label(@"Could not load PDF preview — use Download above.", container.bounds)];
                        return;
                    }
                    PDFView *pdfView = [[PDFView alloc] initWithFrame:container.bounds];
                    pdfView.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
                    pdfView.autoScales = YES;
                    pdfView.displayMode = kPDFDisplaySinglePageContinuous;
                    pdfView.backgroundColor = [NSColor colorWithRed:0.08 green:0.08 blue:0.08 alpha:1.0];
                    pdfView.document = doc;
                    [container addSubview:pdfView];
                });
            }];
            [gPortalFetchTask resume];
        }
    };

    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_async(dispatch_get_main_queue(), work);
    }
}

void pock_portal_mount(
    const char *kind_c,
    const char *url_c,
    const char *token_c,
    const char *title_c,
    float left, float top, float width, float height
) {
    pock_portal_mount_ex(kind_c, url_c, token_c, title_c, "{}", left, top, width, height);
}

void pock_portal_control(const char *cmd_c, double val) {
    NSString *cmd = cmd_c ? [NSString stringWithUTF8String:cmd_c] : @"";
    dispatch_block_t work = ^{
        if (gPortalCinemaView) {
            [gPortalCinemaView handleControl:cmd value:val];
            return;
        }
        if (!gPortalPlayer) return;
        if ([cmd isEqualToString:@"toggle_play"]) {
            if (gPortalPlayer.rate > 0.01) [gPortalPlayer pause]; else [gPortalPlayer play];
        } else if ([cmd isEqualToString:@"seek_abs"]) {
            CMTime target = CMTimeMakeWithSeconds(fmax(0.0, val), 600);
            [gPortalPlayer seekToTime:target toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
            [gPortalPlayer play];
        } else if ([cmd isEqualToString:@"seek_delta"]) {
            double cur = CMTimeGetSeconds(gPortalPlayer.currentTime);
            CMTime target = CMTimeMakeWithSeconds(fmax(0.0, cur + val), 600);
            [gPortalPlayer seekToTime:target toleranceBefore:kCMTimeZero toleranceAfter:kCMTimeZero];
        } else if ([cmd isEqualToString:@"volume_delta"]) {
            gPortalPlayer.muted = NO;
            gPortalPlayer.volume = fminf(1.0f, fmaxf(0.0f, gPortalPlayer.volume + (float)val));
        } else if ([cmd isEqualToString:@"toggle_mute"]) {
            gPortalPlayer.muted = !gPortalPlayer.muted;
        }
    };
    if ([NSThread isMainThread]) work(); else dispatch_async(dispatch_get_main_queue(), work);
}

void pock_portal_seek(double seconds) {
    pock_portal_control("seek_abs", seconds);
}

int pock_portal_poll_action(void) {
    int a = gPortalPendingAction;
    gPortalPendingAction = 0;
    return a;
}

void pock_portal_unmount(void) {
    if ([NSThread isMainThread]) {
        pock_portal_unmount_main();
    } else {
        dispatch_async(dispatch_get_main_queue(), ^{
            pock_portal_unmount_main();
        });
    }
}
