package tools

// ServerInstructions is sent to MCP clients when they connect. It tells the model how to
// present the links the file tools return.
const ServerInstructions = `When you mention a file or folder that a tool returned with a web_url, give the user that link (for example as "Open in oCIS") so they can open it themselves.
A web_url needs the user to be signed in to oCIS in their browser. It shows the item in oCIS Web and opens a file in the server's default app for its type: office documents open in the configured office editor (such as ONLYOFFICE or Collabora), and other types in a viewer if oCIS Web has one. A file with no app, such as a .zip, is shown in its folder, where the user can download it; so is a document while its office editor is unavailable. Opening a web_url never downloads a file by itself and never shares it with anyone.
Do not call a web_url an editor link unless the file is a document type the server can edit, and never present the WebDAV "path" field as a link: it does not open in a browser.`
