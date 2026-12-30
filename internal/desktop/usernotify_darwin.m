//go:build darwin && cgo

// Manual retain/release, as the package's other Objective-C (cgo's CFLAGS
// are the whole package's, and dock_darwin.go and dnd_darwin.go release
// what they make). Everything made here is autoreleased inside the call's
// pool except what's noted; the completion blocks the center copies retain
// what they capture. Core Foundation and Core Graphics objects are released
// where they are made.

#import <AppKit/AppKit.h>
#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>
#import <ImageIO/ImageIO.h>
#import <Intents/Intents.h>
#import <UserNotifications/UserNotifications.h>
#import <objc/message.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern void clackUNAuthDone(uintptr_t h, int granted, char *domain, long code, char *desc);
extern void clackUNStatusDone(uintptr_t h, int status);
extern void clackUNShowDone(uintptr_t h, char *domain, long code, char *desc);
extern void clackUNRich(int wanted, int replaced, int used, char *domain, long code);
extern void clackUNResponse(char *ident, char *category, char *action, char *text, int textInput);

static char *cstr(NSString *s) { return (char *)(s ? s.UTF8String : ""); }

// clack_un_available: an app bundle LaunchServices has a proxy for, which
// is what currentNotificationCenter wants (it raises "bundleProxyForCurrentProcess
// is nil" and aborts without one). Where the private API to ask isn't
// there, the bundle's id and .app path stand in.
int clack_un_available(void) {
	@autoreleasepool {
		NSBundle *b = [NSBundle mainBundle];
		if ([b bundleIdentifier] == nil || ![[[b bundlePath] pathExtension] isEqualToString:@"app"]) {
			return 0;
		}
		Class c = NSClassFromString(@"LSBundleProxy");
		SEL s = NSSelectorFromString(@"bundleProxyForCurrentProcess");
		if (c != nil && [c respondsToSelector:s]) {
			return ((id (*)(Class, SEL))objc_msgSend)(c, s) != nil;
		}
		return 1;
	}
}

// ClackUNDelegate is Electron's NotificationCenterDelegate.
@interface ClackUNDelegate : NSObject <UNUserNotificationCenterDelegate>
@end

@implementation ClackUNDelegate
// Banners while Clack is the frontmost app.
- (void)userNotificationCenter:(UNUserNotificationCenter *)center
       willPresentNotification:(UNNotification *)notification
         withCompletionHandler:(void (^)(UNNotificationPresentationOptions))done {
	done(UNNotificationPresentationOptionList | UNNotificationPresentationOptionBanner | UNNotificationPresentationOptionSound);
}

// The response, to Go (desktop.userNotificationEvent sorts it out).
- (void)userNotificationCenter:(UNUserNotificationCenter *)center
    didReceiveNotificationResponse:(UNNotificationResponse *)response
             withCompletionHandler:(void (^)(void))done {
	@autoreleasepool {
		NSString *text = @"";
		int input = 0;
		if ([response isKindOfClass:[UNTextInputNotificationResponse class]]) {
			NSString *t = [(UNTextInputNotificationResponse *)response userText];
			text = t ? t : @"";
			input = 1;
		}
		UNNotificationRequest *req = [[response notification] request];
		clackUNResponse(cstr([req identifier]), cstr([[req content] categoryIdentifier]), cstr([response actionIdentifier]), cstr(text), input);
	}
	done();
}
@end

static ClackUNDelegate *unDelegate; // kept for good: the center holds its delegate weakly

void clack_un_set_delegate(void) {
	@autoreleasepool {
		@synchronized([ClackUNDelegate class]) {
			if (unDelegate == nil) {
				unDelegate = [[ClackUNDelegate alloc] init];
				[[UNUserNotificationCenter currentNotificationCenter] setDelegate:unDelegate];
			}
		}
	}
}

// NotificationPresenterMac's request: alerts, sounds and badges.
void clack_un_request(uintptr_t h) {
	@autoreleasepool {
		[[UNUserNotificationCenter currentNotificationCenter]
		    requestAuthorizationWithOptions:(UNAuthorizationOptionAlert | UNAuthorizationOptionSound | UNAuthorizationOptionBadge)
		                  completionHandler:^(BOOL granted, NSError *err) {
			                  clackUNAuthDone(h, granted ? 1 : 0, err ? cstr([err domain]) : NULL, err ? (long)[err code] : 0,
			                                  err ? cstr([err localizedDescription]) : NULL);
		                  }];
	}
}

void clack_un_status(uintptr_t h) {
	@autoreleasepool {
		[[UNUserNotificationCenter currentNotificationCenter] getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings *s) {
			clackUNStatusDone(h, (int)[s authorizationStatus]);
		}];
	}
}

static NSString *jsonString(NSDictionary *o, NSString *k) {
	id v = [o objectForKey:k];
	return [v isKindOfClass:[NSString class]] ? v : @"";
}

static BOOL jsonBool(NSDictionary *o, NSString *k) {
	id v = [o objectForKey:k];
	return [v isKindOfClass:[NSNumber class]] && [v boolValue];
}

// ---- inline custom emoji (macOS 15) ----
//
// A communication notification's content may carry an attributed body whose
// custom emoji are adaptive image glyphs, the system's own inline emoji:
// UNNotificationAttributedMessageContext over an INSendMessageIntent. The
// two macOS 15 classes are looked up at run time, so an older SDK still
// builds this and an older macOS shows the plain body.

static Class unGlyphClass(void) { return NSClassFromString(@"NSAdaptiveImageGlyph"); }
static Class unContextClass(void) { return NSClassFromString(@"UNNotificationAttributedMessageContext"); }

int clack_un_inline_emoji(void) {
	@autoreleasepool {
		if (@available(macOS 15.0, *)) {
			return unGlyphClass() != nil && unContextClass() != nil &&
			       [unContextClass() respondsToSelector:NSSelectorFromString(@"contextWithSendMessageIntent:attributedContent:")] &&
			       [NSAttributedString respondsToSelector:NSSelectorFromString(@"attributedStringWithAdaptiveImageGlyph:attributes:")];
		}
		return 0;
	}
}

// unEmojiHEIC is an adaptive image glyph's image content: the first frame of
// blob, centred on a transparent square of at most 160 px, as HEIC whose
// TIFF DocumentName is the glyph's identifier and ImageDescription the text
// it stands for. nil when blob doesn't decode or HEIC can't be written.
static NSData *unEmojiHEIC(NSData *blob, NSString *identifier, NSString *description) {
	CGImageSourceRef source = CGImageSourceCreateWithData((CFDataRef)blob, NULL); // +1
	if (source == NULL) {
		return nil;
	}
	CGImageRef image = CGImageSourceCreateImageAtIndex(source, 0, NULL); // +1
	CFRelease(source);
	if (image == NULL) {
		return nil;
	}
	size_t w = CGImageGetWidth(image), h = CGImageGetHeight(image);
	size_t longest = MAX(w, h);
	if (w == 0 || h == 0 || longest > 4096) {
		CGImageRelease(image);
		return nil;
	}
	size_t side = MIN(longest, (size_t)160);
	CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB); // +1
	CGContextRef canvas = CGBitmapContextCreate(NULL, side, side, 8, 0, space, (CGBitmapInfo)kCGImageAlphaPremultipliedLast); // +1
	CGColorSpaceRelease(space);
	if (canvas == NULL) {
		CGImageRelease(image);
		return nil;
	}
	CGFloat scale = (CGFloat)side / (CGFloat)longest;
	CGFloat dw = (CGFloat)w * scale, dh = (CGFloat)h * scale;
	CGContextSetInterpolationQuality(canvas, kCGInterpolationHigh);
	CGContextDrawImage(canvas, CGRectMake(((CGFloat)side - dw) / 2, ((CGFloat)side - dh) / 2, dw, dh), image);
	CGImageRelease(image);
	CGImageRef square = CGBitmapContextCreateImage(canvas); // +1
	CGContextRelease(canvas);
	if (square == NULL) {
		return nil;
	}
	NSMutableData *out = [NSMutableData data];
	CGImageDestinationRef destination = CGImageDestinationCreateWithData((CFMutableDataRef)out, CFSTR("public.heic"), 1, NULL); // +1
	if (destination == NULL) {
		CGImageRelease(square);
		return nil;
	}
	NSDictionary *properties = @{
		(NSString *)kCGImagePropertyTIFFDictionary : @{
			(NSString *)kCGImagePropertyTIFFDocumentName : identifier,
			(NSString *)kCGImagePropertyTIFFImageDescription : description,
		},
	};
	CGImageDestinationAddImage(destination, square, (CFDictionaryRef)properties);
	BOOL ok = CGImageDestinationFinalize(destination);
	CFRelease(destination);
	CGImageRelease(square);
	return ok ? out : nil;
}

// unRichBody is body with each emoji's :shortcode: replaced by its glyph;
// nil when none was. The glyphs made go into glyphs when it isn't nil.
static NSAttributedString *unRichBody(NSString *body, NSArray *emoji, int *replaced, NSMutableArray *glyphs) {
	*replaced = 0;
	if (!clack_un_inline_emoji()) {
		return nil;
	}
	SEL initContent = NSSelectorFromString(@"initWithImageContent:");
	SEL fromGlyph = NSSelectorFromString(@"attributedStringWithAdaptiveImageGlyph:attributes:");
	NSMutableAttributedString *text = [[[NSMutableAttributedString alloc] initWithString:body] autorelease];
	for (id e in emoji) {
		if (![e isKindOfClass:[NSDictionary class]]) {
			continue;
		}
		NSString *code = jsonString(e, @"shortcode");
		NSString *ident = jsonString(e, @"id");
		NSString *encoded = jsonString(e, @"data");
		if ([code length] == 0 || [ident length] == 0 || [encoded length] == 0) {
			continue;
		}
		NSString *token = [NSString stringWithFormat:@":%@:", code];
		if ([[text string] rangeOfString:token options:NSLiteralSearch].location == NSNotFound) {
			continue;
		}
		NSData *blob = [[[NSData alloc] initWithBase64EncodedString:encoded options:0] autorelease];
		NSData *heic = blob ? unEmojiHEIC(blob, [@"io.github.some-du6e.clack.emoji." stringByAppendingString:ident], token) : nil;
		if (heic == nil) {
			continue;
		}
		id glyph = [((id (*)(id, SEL, NSData *))objc_msgSend)([(id)unGlyphClass() alloc], initContent, heic) autorelease];
		if (glyph == nil) {
			continue;
		}
		NSAttributedString *one = ((id (*)(Class, SEL, id, NSDictionary *))objc_msgSend)([NSAttributedString class], fromGlyph, glyph, @{});
		if (one == nil) {
			continue;
		}
		[glyphs addObject:glyph];
		NSRange r = [[text string] rangeOfString:token options:NSLiteralSearch];
		while (r.location != NSNotFound) {
			[text replaceCharactersInRange:r withAttributedString:one];
			(*replaced)++;
			NSUInteger from = r.location + [one length];
			r = [[text string] rangeOfString:token options:NSLiteralSearch range:NSMakeRange(from, [text length] - from)];
		}
	}
	return *replaced > 0 ? text : nil;
}

// unInlineEmoji is content as a communication notification with the custom
// emoji of o drawn in its body, or content itself: without custom emoji,
// before macOS 15, or when the system refuses (NSError or exception). The
// category and thread stay content's, so its buttons and grouping do too.
static UNNotificationContent *unInlineEmoji(UNMutableNotificationContent *content, NSDictionary *o) {
	NSArray *emoji = [o objectForKey:@"emoji"];
	if (![emoji isKindOfClass:[NSArray class]] || [emoji count] == 0) {
		return content;
	}
	if (@available(macOS 15.0, *)) {
		int wanted = (int)[emoji count], replaced = 0;
		@try {
			NSAttributedString *body = unRichBody([content body], emoji, &replaced, nil);
			if (body == nil) {
				clackUNRich(wanted, 0, 0, NULL, 0);
				return content;
			}
			NSString *name = jsonString(o, @"senderName");
			if ([name length] == 0) {
				name = [content title];
			}
			INPersonHandle *handle = [[[INPersonHandle alloc] initWithValue:name type:INPersonHandleTypeUnknown] autorelease];
			INPerson *sender = [[[INPerson alloc] initWithPersonHandle:handle
			                                            nameComponents:nil
			                                               displayName:name
			                                                     image:nil
			                                         contactIdentifier:nil
			                                          customIdentifier:nil] autorelease];
			NSString *conversation = jsonString(o, @"conversationId");
			INSendMessageIntent *intent = [[[INSendMessageIntent alloc] initWithRecipients:nil
			                                                           outgoingMessageType:INOutgoingMessageTypeOutgoingMessageText
			                                                                       content:[content body]
			                                                            speakableGroupName:nil
			                                                        conversationIdentifier:[conversation length] > 0 ? conversation : nil
			                                                                   serviceName:nil
			                                                                        sender:sender
			                                                                   attachments:nil] autorelease];
			id context = ((id (*)(Class, SEL, id, id))objc_msgSend)(unContextClass(), NSSelectorFromString(@"contextWithSendMessageIntent:attributedContent:"), intent, body);
			NSError *err = nil;
			UNNotificationContent *updated = context ? [content contentByUpdatingWithProvider:context error:&err] : nil;
			if (updated == nil || err != nil) {
				clackUNRich(wanted, replaced, 0, err ? cstr([err domain]) : "Clack", err ? (long)[err code] : 0);
				return content;
			}
			// the title, subtitle, buttons and group stay Slack's
			if (![[updated title] isEqualToString:[content title]] || ![[updated subtitle] isEqualToString:[content subtitle]] ||
			    ![[updated categoryIdentifier] isEqualToString:[content categoryIdentifier]] ||
			    ![[updated threadIdentifier] isEqualToString:[content threadIdentifier]]) {
				UNMutableNotificationContent *kept = [[updated mutableCopy] autorelease];
				[kept setTitle:[content title]];
				[kept setSubtitle:[content subtitle]];
				[kept setCategoryIdentifier:[content categoryIdentifier]];
				[kept setThreadIdentifier:[content threadIdentifier]];
				updated = kept;
			}
			clackUNRich(wanted, replaced, 1, NULL, 0);
			return updated;
		} @catch (NSException *e) {
			clackUNRich(wanted, replaced, 0, "NSException", 0);
		}
	}
	return content;
}

// clack_un_rich_report is unRichBody's result for json
// (desktop.inlineEmojiReport), malloc'd; the tests read it.
char *clack_un_rich_report(const char *json) {
	@autoreleasepool {
		id o = [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:json length:strlen(json)] options:0 error:nil];
		int replaced = 0;
		NSMutableArray *glyphs = [NSMutableArray array];
		NSAttributedString *body = nil;
		if ([o isKindOfClass:[NSDictionary class]] && [[o objectForKey:@"emoji"] isKindOfClass:[NSArray class]]) {
			body = unRichBody(jsonString(o, @"body"), [o objectForKey:@"emoji"], &replaced, glyphs);
		}
		NSMutableArray *identifiers = [NSMutableArray array];
		NSMutableArray *descriptions = [NSMutableArray array];
		for (id g in glyphs) {
			[identifiers addObject:[g valueForKey:@"contentIdentifier"] ?: @""];
			[descriptions addObject:[g valueForKey:@"contentDescription"] ?: @""];
		}
		NSData *out = [NSJSONSerialization dataWithJSONObject:@{
			@"replaced" : @(replaced),
			@"text" : body ? [body string] : @"",
			@"identifiers" : identifiers,
			@"descriptions" : descriptions,
		}
		                                              options:0
		                                                error:nil];
		return strndup(out ? [out bytes] : "{}", out ? [out length] : 2);
	}
}

// unAdd is ScheduleNotification's addNotificationRequest. plain, when not
// nil, is req without its inline emoji: added instead if the center refuses
// req, so custom emoji never cost a notification.
static void unAdd(UNUserNotificationCenter *center, UNNotificationRequest *req, UNNotificationRequest *plain, uintptr_t h) {
	[center addNotificationRequest:req
	         withCompletionHandler:^(NSError *err) {
		         if (err != nil && plain != nil) {
			         clackUNRich(0, 0, 0, cstr([err domain]), (long)[err code]);
			         unAdd(center, plain, nil, h);
			         return;
		         }
		         clackUNShowDone(h, err ? cstr([err domain]) : NULL, err ? (long)[err code] : 0, err ? cstr([err localizedDescription]) : NULL);
	         }];
}

// clack_un_show is CocoaNotification::Show and ScheduleNotification for
// the options in json (desktop.UserNotification). The category goes in
// before the request: setNotificationCategories and addNotificationRequest
// travel in order on the center's connection, so the buttons are there
// when the notification is.
void clack_un_show(const char *json, uintptr_t h) {
	@autoreleasepool {
		id parsed = [NSJSONSerialization JSONObjectWithData:[NSData dataWithBytes:json length:strlen(json)] options:0 error:nil];
		if (![parsed isKindOfClass:[NSDictionary class]]) {
			clackUNShowDone(h, "Clack", 1, "the notification's options didn't parse");
			return;
		}
		NSDictionary *o = parsed;
		UNMutableNotificationContent *content = [[[UNMutableNotificationContent alloc] init] autorelease];
		[content setTitle:jsonString(o, @"title")];
		[content setSubtitle:jsonString(o, @"subtitle")];
		[content setBody:jsonString(o, @"body")];
		NSString *group = jsonString(o, @"groupId");
		if ([group length] > 0) {
			[content setThreadIdentifier:group];
		}
		NSString *sound = jsonString(o, @"sound");
		if (jsonBool(o, @"silent")) {
			[content setSound:nil];
		} else if ([sound length] == 0) {
			[content setSound:[UNNotificationSound defaultSound]];
		} else {
			[content setSound:[UNNotificationSound soundNamed:sound]];
		}

		id texts = [o objectForKey:@"actions"];
		if (![texts isKindOfClass:[NSArray class]]) {
			texts = @[];
		}
		BOOL reply = jsonBool(o, @"hasReply");
		NSString *close = jsonString(o, @"closeButtonText");
		UNNotificationCategory *category = nil;
		if (reply || [texts count] > 0 || [close length] > 0) {
			NSMutableArray *actions = [NSMutableArray array];
			NSMutableString *actionString = [NSMutableString string];
			if (reply) {
				NSString *title = @"Reply"; // IDS_MAC_NOTIFICATION_INLINE_REPLY_BUTTON
				NSString *placeholder = jsonString(o, @"replyPlaceholder");
				[actions addObject:[UNTextInputNotificationAction actionWithIdentifier:@"REPLY_ACTION"
				                                                                 title:title
				                                                               options:UNNotificationActionOptionNone
				                                                  textInputButtonTitle:title
				                                                  textInputPlaceholder:placeholder]];
				[actionString appendFormat:@"REPLY_%@_%@", title, placeholder];
			}
			int i = 0;
			for (id t in texts) {
				NSString *text = ([t isKindOfClass:[NSString class]] && [(NSString *)t length] > 0) ? t : @"Show"; // IDS_NOTIFICATION_SHOW_BUTTON
				[actions addObject:[UNNotificationAction actionWithIdentifier:[NSString stringWithFormat:@"ACTION_%d", i]
				                                                        title:text
				                                                      options:UNNotificationActionOptionNone]];
				[actionString appendFormat:@"ACTION_%d_%@", i, text];
				i++;
			}
			if ([close length] > 0) {
				[actions addObject:[UNNotificationAction actionWithIdentifier:@"CLOSE_ACTION" title:close options:UNNotificationActionOptionNone]];
				[actionString appendFormat:@"CLOSE_%@", close];
			}
			NSString *cid = [NSString stringWithFormat:@"CATEGORY_%lu", (unsigned long)[actionString hash]];
			category = [UNNotificationCategory categoryWithIdentifier:cid
			                                                  actions:actions
			                                        intentIdentifiers:@[]
			                                                  options:UNNotificationCategoryOptionCustomDismissAction];
			[content setCategoryIdentifier:cid];
		}

		NSString *ident = jsonString(o, @"id");
		if ([ident length] == 0) {
			ident = [[NSUUID UUID] UUIDString];
		}
		UNNotificationRequest *req = [UNNotificationRequest requestWithIdentifier:ident content:content trigger:nil];
		UNNotificationRequest *plain = nil;
		UNNotificationContent *rich = unInlineEmoji(content, o);
		if (rich != content) {
			plain = req;
			req = [UNNotificationRequest requestWithIdentifier:ident content:rich trigger:nil];
		}
		UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
		if (category == nil) {
			unAdd(center, req, plain, h);
			return;
		}
		[center getNotificationCategoriesWithCompletionHandler:^(NSSet<UNNotificationCategory *> *existing) {
			if (![existing containsObject:category]) {
				NSMutableSet *updated = existing ? [existing mutableCopy] : [[NSMutableSet alloc] init]; // +1
				[updated addObject:category];
				[center setNotificationCategories:updated];
				[updated release];
			}
			unAdd(center, req, plain, h);
		}];
	}
}
