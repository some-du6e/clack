package slackc

// ChatTabsTopBarCSS keeps Slick ChatTabs' "full width" tab bar (its default
// since Slick ef6697432) off the channel header. The plugin positions that
// bar absolutely and makes room with padding on Slack's
// .p-client_workspace__tabpanel, the parent of its layout div. Clack has no
// such element around ClientPrimaryView's tree, so here the layout div is a
// column instead: the bar in flow, the primary view in what is left. The bar
// spans the primary view only, not the sidebar too.
const ChatTabsTopBarCSS = `
.slick-chat-tabs-layout[data-position=top]{display:flex !important;flex-direction:column;height:100%;min-height:0}
.slick-chat-tabs-layout[data-position=top] > .slick-chat-tabs{position:relative !important;flex:none}
.slick-chat-tabs-layout[data-position=top] > :not(.slick-chat-tabs):not(.slick-chat-tabs__picker){flex:1 1 0;min-height:0;min-width:0}
`
