package slackc

// ChatTabsTopBarCSS lays out Slick ChatTabs' "full width" tab bar (its
// default since Slick ef6697432). The plugin positions that bar absolutely
// and makes room with padding on Slack's .p-client_workspace__tabpanel,
// which holds its layout div beside the sidebar and secondary view. Clack's
// tree for ClientPrimaryView is instead laid out over that whole workspace,
// so here the layout div is a column: the bar in flow across the top, the
// primary view in what is left (the ui package puts the other columns
// beside it).
const ChatTabsTopBarCSS = `
.slick-chat-tabs-layout[data-position=top]{display:flex !important;flex-direction:column;height:100%;min-height:0}
.slick-chat-tabs-layout[data-position=top] > .slick-chat-tabs{position:relative !important;flex:none}
.slick-chat-tabs-layout[data-position=top] > :not(.slick-chat-tabs):not(.slick-chat-tabs__picker){flex:1 1 0;min-height:0;min-width:0}
`
