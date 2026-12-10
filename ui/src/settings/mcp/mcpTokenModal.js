import { mcpURL } from "./pageMCPSettings";

const EXPIRATIONS = [
    { value: 0, label: "Never" },
    { value: 30, label: "30 days" },
    { value: 90, label: "90 days" },
    { value: 365, label: "1 year" },
];

const MODES = [
    { value: true, label: "Read only", help: "View data, settings and logs. Cannot change anything." },
    { value: false, label: "Full control", help: "Everything a superuser can do, including deleting data." },
];

/**
 * Opens a modal to create a new MCP token and show how to use it.
 */
export function openMCPTokenModal(settings = {}) {
    app.store.errors = null; // reset

    const modal = mcpTokenModal(settings);
    document.body.appendChild(modal);
    app.modals.open(modal);
}

function mcpTokenModal(settings) {
    const uniqueId = "mcp_token_" + app.utils.randomString();
    const url = mcpURL();

    const data = store({
        name: "",
        readOnly: true,
        days: 0,
        isEnabled: settings.isEnabled,
        isSaving: false,
        isTesting: false,
        token: "", // the created one
        testOk: false,
        testMessage: "",
    });

    async function create() {
        if (data.isSaving) {
            return;
        }

        data.isSaving = true;

        try {
            const result = await app.pb.send("/api/mcp/tokens", {
                method: "POST",
                requestKey: uniqueId,
                body: { name: data.name, readOnly: data.readOnly, days: data.days },
            });
            data.token = result.token;
            settings.onchange?.();
        } catch (err) {
            app.checkApiError(err);
        }

        data.isSaving = false;
    }

    // connects in the same way as the AI apps
    async function test() {
        data.isTesting = true;
        data.testMessage = "";

        try {
            const response = await fetch(url, {
                method: "POST",
                headers: {
                    "Authorization": "Bearer " + data.token,
                    "Content-Type": "application/json",
                    "Accept": "application/json, text/event-stream",
                },
                body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
            });
            const body = await response.json();
            if (!response.ok || !body.result) {
                throw new Error(body.message || body.error?.message || `status ${response.status}`);
            }
            data.testOk = true;
            data.testMessage = `Works from this computer, ${body.result.tools.length} tools.`;
            settings.onchange?.();
        } catch (err) {
            data.testOk = false;
            data.testMessage = "Cannot connect: " + err.message;
        }

        data.isTesting = false;
    }

    function tabs() {
        const appName = (app.store.settings?.meta?.appName || "").toLowerCase().replace(/[^a-z0-9]+/g, "-");
        const name = ("pocketbase-" + appName).replace(/-+$/, "");
        const header = "Authorization: Bearer " + data.token;
        const command = `claude mcp add --transport http ${name} ${url} --header "${header}"`;

        return [
            {
                title: "Claude Code",
                value: command,
                help: "Run it in a terminal and restart Claude Code.",
            },
            {
                title: "Tell an AI",
                value: [
                    `Connect to my PocketBase MCP server and name it "${name}".`,
                    `- Transport: HTTP`,
                    `- URL: ${url}`,
                    `- Header: ${header}`,
                    `In Claude Code run: ${command}`,
                    `The token is secret so don't commit it or save it anywhere else. Once connected call server_info.`,
                ].join("\n"),
                help: "Paste it in a chat with an AI that can run commands.",
            },
            {
                title: "JSON config",
                value: JSON.stringify(
                    { mcpServers: { [name]: { type: "http", url, headers: { Authorization: "Bearer " + data.token } } } },
                    null,
                    2,
                ),
                help: "For Cursor and other apps, e.g. in mcp.json.",
            },
            {
                title: "Token",
                value: data.token,
                help: "Send it as \"Authorization: Bearer ...\" header.",
            },
        ];
    }

    function formContent() {
        return t.form(
            {
                id: uniqueId,
                className: "modal-content",
                autocomplete: "off",
                inert: () => data.isSaving,
                onsubmit: (e) => {
                    e.preventDefault();
                    create();
                },
            },
            t.div(
                { className: "grid sm" },
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.label({ htmlFor: uniqueId + "_name" }, "Name"),
                        t.input({
                            id: uniqueId + "_name",
                            name: "name",
                            type: "text",
                            required: true,
                            autofocus: true,
                            maxLength: 50,
                            pattern: "[A-Za-z0-9_ .\\-]+",
                            title: "English letters, digits, spaces, _ - and .",
                            placeholder: "e.g. claude laptop",
                            value: () => data.name,
                            oninput: (e) => (data.name = e.target.value),
                        }),
                    ),
                ),
                MODES.map((mode) => {
                    const id = uniqueId + "_mode_" + mode.value;
                    return t.div(
                        { className: "col-lg-12" },
                        t.div(
                            { className: "field" },
                            t.input({
                                id,
                                type: "radio",
                                name: uniqueId + "_mode",
                                checked: () => data.readOnly == mode.value,
                                onchange: () => (data.readOnly = mode.value),
                            }),
                            t.label({ htmlFor: id }, mode.label),
                        ),
                        t.div({ className: "field-help" }, mode.help),
                    );
                }),
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.label({ htmlFor: uniqueId + "_days" }, "Expires"),
                        app.components.select({
                            id: uniqueId + "_days",
                            name: "days",
                            required: true,
                            options: EXPIRATIONS,
                            value: () => data.days,
                            onchange: (selected) => (data.days = selected?.[0]?.value || 0),
                        }),
                    ),
                ),
            ),
        );
    }

    function resultContent() {
        return t.div(
            { className: "modal-content" },
            t.div(
                { className: "alert success m-b-sm" },
                t.div({ className: "content" }, "Copy it now, the token will not be shown again."),
            ),
            t.div(
                { hidden: () => data.isEnabled, className: "alert warning m-b-sm" },
                t.div(
                    { className: "content flex gap-10" },
                    t.span(null, "The MCP server is off."),
                    t.button(
                        {
                            type: "button",
                            className: "btn sm",
                            onclick: async () => {
                                data.isEnabled = await settings.onenable?.();
                            },
                        },
                        t.span({ className: "txt" }, "Turn on"),
                    ),
                ),
            ),
            app.components.codeBlockTabs({
                tabs: tabs().map((tab) => ({
                    title: tab.title,
                    language: "plain",
                    value: tab.value,
                    footnote: () =>
                        t.div(
                            { className: "flex gap-10" },
                            t.button(
                                {
                                    type: "button",
                                    className: "btn sm",
                                    onclick: () => {
                                        app.utils.copyToClipboard(tab.value);
                                        app.toasts.success("Copied.");
                                    },
                                },
                                t.i({ className: "ri-file-copy-line", ariaHidden: true }),
                                t.span({ className: "txt" }, "Copy"),
                            ),
                            t.span({ className: "txt-hint" }, tab.help),
                        ),
                })),
            }),
            t.hr(),
            t.div(
                { className: "flex gap-10" },
                t.button(
                    {
                        type: "button",
                        className: () => `btn sm secondary ${data.isTesting ? "loading" : ""}`,
                        disabled: () => data.isTesting,
                        onclick: test,
                    },
                    t.span({ className: "txt" }, "Test connection"),
                ),
                t.span({
                    role: "status",
                    className: () => data.testOk ? "txt-success" : "txt-danger",
                    textContent: () => data.testMessage,
                }),
            ),
            t.p(
                {
                    className: "txt-hint txt-sm m-t-sm",
                    hidden: !/^(localhost$|127\.|\[::1\])/.test(new URL(url).hostname),
                },
                "This URL works only on this computer. For another one, open this page with the server's IP and create the token there.",
            ),
        );
    }

    const modal = t.div(
        {
            pbEvent: "mcpTokenModal",
            className: "modal popup",
            onbeforeclose: () => !data.isSaving,
            onafterclose: (el) => el?.remove(),
        },
        t.header(
            { className: "modal-header" },
            t.h6({ className: "modal-title" }, () => data.token ? `Connect with "${data.name}"` : "New MCP token"),
        ),
        () => data.token ? resultContent() : formContent(),
        t.footer(
            { className: "modal-footer" },
            t.button(
                {
                    type: "button",
                    className: "btn transparent m-r-auto",
                    disabled: () => data.isSaving,
                    onclick: () => app.modals.close(modal),
                },
                t.span({ className: "txt" }, () => data.token ? "Close" : "Cancel"),
            ),
            t.button(
                {
                    "html-form": uniqueId,
                    type: "submit",
                    hidden: () => !!data.token,
                    className: () => `btn ${data.isSaving ? "loading" : ""}`,
                    disabled: () => data.isSaving,
                },
                t.span({ className: "txt" }, "Create"),
            ),
        ),
    );

    return modal;
}
