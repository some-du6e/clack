package slackc

import (
	"strconv"
	"strings"
)

// slackHelperCSS is Slack's utility classes (slack-kit-helpers,
// d241d58a4b472cae) that plugins put on their own elements (LastSeen's
// .padding_left_50, CustomNameRecording's .margin_left_25). Unlayered, as
// in Slack, and ahead of the component rules, which come later there too.
func slackHelperCSS() string {
	var b strings.Builder
	// .margin_25 … .padding_left_600: a step of 25 is 4px
	steps := []int{0, 25, 50, 75, 100, 125, 150, 175, 200, 250, 300, 400, 500, 600}
	for _, prop := range []string{"margin", "padding"} {
		for _, side := range []string{"", "top", "right", "bottom", "left"} {
			for _, n := range steps {
				class, decl := prop, prop
				if side != "" {
					class, decl = prop+"_"+side, prop+"-"+side
				}
				px := "0"
				if n > 0 {
					px = strconv.Itoa(n*4/25) + "px"
				}
				b.WriteString("." + class + "_" + strconv.Itoa(n) + "{" + decl + ":" + px + "}\n")
			}
		}
	}
	b.WriteString(slackTextAndFlexHelperCSS)
	return b.String()
}

const slackTextAndFlexHelperCSS = `
.normal{font-weight:400}
.bold{font-weight:var(--custom-font-weight-bold,700)}
.italic{font-style:italic}
.no_underline{text-decoration:none}
.no_wrap{white-space:nowrap}
.position_relative{position:relative}
.position_absolute{position:absolute}
.display_none{display:none}
.align_left{text-align:left}
.align_center{text-align:center}
.align_right{text-align:right}
.full_width{width:100%;max-width:100%}
.no_min_width{min-width:0}
.no_min_height{min-height:0}
.no_border{border:none}
.display_flex{display:flex}
.align_items_center{align-items:center}
.align_items_baseline{align-items:baseline}
.align_items_start{align-items:flex-start}
.align_items_end{align-items:flex-end}
.align_self_center{align-self:center}
.align_self_start{align-self:flex-start}
.align_self_end{align-self:flex-end}
.align_self_stretch{align-self:stretch}
.justify_content_center{justify-content:center}
.justify_content_between{justify-content:space-between}
.justify_content_start{justify-content:flex-start}
.justify_content_end{justify-content:flex-end}
.flex_direction_column{flex-direction:column}
.flex_none{flex:none}
.flex_one{flex:1}
.flex_wrap{flex-wrap:wrap}
.flex_nowrap{flex-wrap:nowrap}
.flex_shrink_none{flex-shrink:0}
.overflow_ellipsis{text-overflow:ellipsis;white-space:nowrap;display:block;overflow:hidden}
.no_margin{margin:0}
.no_top_margin{margin-top:0}
.no_bottom_margin{margin-bottom:0}
.no_left_margin{margin-left:0}
.no_right_margin{margin-right:0}
.no_padding{padding:0}
.no_top_padding{padding-top:0}
.no_bottom_padding{padding-bottom:0}
.no_left_padding{padding-left:0}
.no_right_padding{padding-right:0}
`

// slackFormCSS is Slack's own form and link-button rules
// (client-boot-styles cf726c4f2eaecc74, verbatim) for the plain elements
// plugins build forms from (FocusProfiles' editor).
const slackFormCSS = `
.c-link--button{color:var(--dt_color-content-hgl-1);font-family:inherit;font-size:inherit;font-stretch:inherit;font-style:inherit;font-variant:inherit;font-weight:inherit;line-height:inherit;overflow:initial;text-align:initial;vertical-align:initial;cursor:pointer;vertical-align:baseline;background:0 0;border:0;margin:0;padding:0;text-decoration:none}
.c-link--button:hover,.c-link--button:focus,.c-link--button:active{outline:none}
.c-link--button:hover,.c-link--button:active{text-decoration:underline}
.c-hint{color:var(--dt_color-content-ter);text-wrap:pretty;margin:4px 0 20px;font-size:13px;font-weight:400;line-height:1.38462}
.c-input_text{border-radius:var(--sk_input_styles-radius,8px);border:1px solid var(--dt_color-otl-pry);box-sizing:border-box;width:100%;height:36px;color:var(--dt_color-content-pry);background-color:var(--dt_color-base-pry);margin:0 0 20px;padding:4px 12px;font-size:15px;line-height:normal;transition:border 80ms ease-out,box-shadow 80ms ease-out}
.c-input_text:focus{box-shadow:0 0 0 1px var(--sk_focused-shadow-color,var(--dt_color-otl-hgl-1)), 0 0 0 5px color-mix(in srgb, var(--sk_focused-shadow-color,var(--dt_color-otl-hgl-1)) 30%, transparent);border-radius:var(--sk_input_styles-radius,8px);appearance:none;border-color:#0000;outline:none}
.c-input_text::placeholder{color:var(--dt_color-content-ter)}
.c-input_text--with_icon{padding-left:28px}
.c-label{font-size:15px;line-height:1.46667;font-weight:var(--custom-font-weight-bold,700)}
.c-label__text{padding-bottom:8px;display:block}
.c-label__subtext{color:var(--dt_color-content-ter);font-weight:400;display:block}
.c-label--inline{vertical-align:middle;align-items:baseline;margin-bottom:4px;display:flex}
.c-label--inline .c-label__text{order:1;padding-bottom:0;font-weight:400;position:relative;top:-1px}
.c-label--pointer{cursor:pointer}
.c-legend{font-size:15px;line-height:1.46667;font-weight:var(--custom-font-weight-bold,700);margin:0 0 4px;display:block}
.c-fieldset{border:none;margin:0 0 20px;padding:0}
`
