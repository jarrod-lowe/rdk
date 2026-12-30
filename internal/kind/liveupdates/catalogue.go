package liveupdates

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "Pages listen with a login token, over a WebSocket, and functions that connect with `profile: send` send.\n" +
	"The function's method for a channel is asked once, when a page starts to listen. Someone who loses access\n" +
	"after that, or signs out, gets messages until the connection ends, which AWS does after 24 hours at most.\n\n" +
	"- Send only what does little harm if it is seen late, such as IDs, and never content.\n" +
	"- When someone loses access, change the value in the channel's name.\n" +
	"- A page has to close its connection when its user signs out.\n" +
	"- A message can be lost, arrive twice, or come out of order, so a page also has to catch up by itself.\n\n" +
	"Each channel's name starts with a slash and the name of the live updates in AWS. The functions' log says\n" +
	"that someone was refused and why, but not who, or which channel. AppSync's own log is off, as it could\n" +
	"have login tokens in it."
