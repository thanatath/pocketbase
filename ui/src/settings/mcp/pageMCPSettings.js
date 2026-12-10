import { settingsSidebar } from "../settingsSidebar";
import { openMCPTokenModal } from "./mcpTokenModal";

const NETWORK_PRESETS = [
    { label: "This computer", ips: ["127.0.0.0/8", "::1"] },
    { label: "All private networks", ips: ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"] },
    { label: "Tailscale", ips: ["100.64.0.0/10"] },
];

export function mcpURL() {
    return new URL(app.pb.buildURL("/api/mcp"), window.location.href).href;
}

export function pageMCPSettings(route) {
    app.store.title = "MCP";
    app.store.errors = null;

    const data = store({
        isLoading: false,
        isSaving: false,
        mcp: null,
        newNetwork: "",
        get status() {
            return getStatus(data.mcp);
        },
    });

    async function load() {
        data.isLoading = true;

        try {
            data.mcp = await app.pb.send("/api/mcp/settings", { method: "GET", requestKey: "mcpSettings" });
            data.isLoading = false;
        } catch (err) {
            if (!err.isAbort) {
                app.checkApiError(err);
                data.isLoading = false;
            }
        }
    }

    // returns true on success
    async function save(body, message) {
        if (data.isSaving) {
            return false;
        }

        data.isSaving = true;

        try {
            data.mcp = await app.pb.send("/api/mcp/settings", { method: "PATCH", body, requestKey: null });
            app.store.errors = null;
            app.toasts.success(message);
            return true;
        } catch (err) {
            app.checkApiError(err);
            return false;
        } finally {
            data.isSaving = false;
        }
    }

    function addNetworks(ips) {
        const all = [...new Set([...data.mcp.allowedIPs, ...ips])];
        return save({ allowedIPs: all }, "Allowed " + ips.join(", ") + ".");
    }

    function removeNetwork(ip) {
        save({ allowedIPs: data.mcp.allowedIPs.filter((v) => v != ip) }, `Removed ${ip}.`);
    }

    function newToken() {
        openMCPTokenModal({
            isEnabled: data.mcp.enabled,
            onenable: () => save({ enabled: true }, "The MCP server is on."),
            onchange: load,
        });
    }

    function deleteToken(token) {
        app.modals.confirm(
            `Do you really want to delete the token "${token.name}"? Everything that uses it will immediately lose access.`,
            async () => {
                try {
                    await app.pb.send("/api/mcp/tokens/" + token.id, { method: "DELETE" });
                    app.toasts.success(`Deleted "${token.name}".`);
                    load();
                } catch (err) {
                    app.checkApiError(err);
                }
            },
        );
    }

    function statusCard() {
        return t.section(
            { rid: "status", className: "m-b-base" },
            t.div(
                { className: "flex gap-10 m-b-sm" },
                t.div({ className: "txt-lg" }, "MCP server"),
                t.span({
                    className: () => `label mcp-status ${data.status.className}`,
                    textContent: () => data.status.label,
                }),
                app.components.refreshButton({
                    className: "btn sm transparent secondary circle",
                    onclick: load,
                }),
            ),
            t.p(
                { className: "txt-hint m-b-sm" },
                "Lets AI apps such as Claude work with this PocketBase: data, users, schema, settings, backups, crons and logs.",
            ),
            t.div(
                { className: "field m-b-sm" },
                t.input({
                    id: "mcp_enabled",
                    type: "checkbox",
                    className: "switch",
                    disabled: () => data.isSaving,
                    checked: () => data.mcp.enabled,
                    onchange: async (e) => {
                        const enabled = e.target.checked;
                        const ok = await save({ enabled }, `The MCP server is ${enabled ? "on" : "off"}.`);
                        if (!ok) {
                            e.target.checked = !enabled;
                        }
                    },
                }),
                t.label({ htmlFor: "mcp_enabled" }, "Enable the MCP server"),
            ),
            () => {
                if (!data.status.help) {
                    return;
                }
                return t.div(
                    { className: "alert warning m-b-sm", role: "status" },
                    t.div({ className: "content" }, data.status.help),
                );
            },
            t.div(
                { className: "list" },
                row("URL", t.span({ className: "txt-code mcp-url" }, mcpURL()), copyURLButton()),
                () => {
                    const status = data.mcp.status;
                    return row(
                        "Your IP",
                        t.span({ className: "txt-code" }, status.currentIP),
                        status.currentIPAllowed
                            ? t.span({ className: "label success" }, "Allowed")
                            : t.span({ className: "label warning" }, "Not allowed"),
                    );
                },
                () => {
                    const status = data.mcp.status;
                    return row(
                        "Tools",
                        t.span(null, `${status.totalTools} with full control, ${status.totalReadTools} with read only`),
                    );
                },
                () => {
                    const last = lastSeen(data.mcp.tokens);
                    return row(
                        "Last connection",
                        t.span(
                            { className: last ? "" : "txt-hint" },
                            last
                                ? `${app.utils.toLocalDatetime(last.time).slice(0, 16)} from ${last.ip} (${last.name})`
                                : "None since the server was started",
                        ),
                    );
                },
                () => {
                    const blocked = data.mcp.status.lastBlocked;
                    if (!blocked) {
                        return;
                    }

                    const canAllow = blocked.reason.includes("allowed networks")
                        && blocked.ip != "(invalid)"
                        && !data.mcp.allowedIPs.includes(blocked.ip);

                    return row(
                        "Last blocked",
                        t.span(
                            null,
                            `${app.utils.toLocalDatetime(blocked.time).slice(0, 16)} from ${blocked.ip}: ${blocked.reason}`,
                        ),
                        canAllow && t.button(
                            {
                                type: "button",
                                className: "btn sm secondary",
                                onclick: () => addNetworks([blocked.ip]),
                            },
                            t.span({ className: "txt" }, "Allow this IP"),
                        ),
                    );
                },
                () => {
                    const missing = data.mcp.status.missingRoutes;
                    if (!missing.length) {
                        return;
                    }
                    return row(
                        "Routes without tool",
                        t.span({ className: "txt-code txt-sm" }, missing.join(", ")),
                        t.span({ className: "label warning" }, "Uses api_request"),
                    );
                },
            ),
        );
    }

    function networksCard() {
        const mine = myNetwork(data.mcp.status.currentIP);
        const presets = (mine ? [{ label: "My network " + mine, ips: [mine] }] : []).concat(NETWORK_PRESETS);

        return t.section(
            { rid: "networks", className: "m-b-base" },
            t.div({ className: "txt-lg m-b-sm" }, "Who can connect"),
            t.p(
                { className: "txt-hint m-b-sm" },
                "Only these IPs and subnets can use the MCP server, even with a valid token.",
            ),
            t.div(
                { className: "list" },
                () => {
                    return data.mcp.allowedIPs.map((ip) => {
                        return t.div(
                            { className: "list-item" },
                            t.div({ className: "content" }, t.span({ className: "txt-code" }, ip)),
                            t.nav(
                                { className: "actions" },
                                t.button(
                                    {
                                        type: "button",
                                        className: "btn sm circle secondary transparent",
                                        ariaLabel: app.attrs.tooltip(`Remove ${ip}`),
                                        disabled: () => data.isSaving || data.mcp.allowedIPs.length < 2,
                                        onclick: () => removeNetwork(ip),
                                    },
                                    t.i({ className: "ri-delete-bin-7-line", ariaHidden: true }),
                                ),
                            ),
                        );
                    });
                },
            ),
            t.form(
                {
                    className: "flex gap-10 m-t-sm",
                    onsubmit: async (e) => {
                        e.preventDefault();
                        const ips = app.utils.splitNonEmpty(data.newNetwork, ",");
                        if (ips.length && await addNetworks(ips)) {
                            data.newNetwork = "";
                        }
                    },
                },
                t.div(
                    { className: "field flex-fill" },
                    t.label({ htmlFor: "mcp_network" }, "IP or subnet"),
                    t.input({
                        id: "mcp_network",
                        name: "allowedIPs",
                        type: "text",
                        className: "txt-code",
                        placeholder: "e.g. 192.168.0.0/24",
                        value: () => data.newNetwork,
                        oninput: (e) => (data.newNetwork = e.target.value),
                    }),
                ),
                t.button(
                    { type: "submit", className: "btn", disabled: () => data.isSaving || !data.newNetwork.trim() },
                    t.span({ className: "txt" }, "Add"),
                ),
            ),
            t.div(
                { className: "flex gap-5 m-t-10" },
                () => {
                    return presets
                        .filter((p) => !p.ips.every((ip) => data.mcp.allowedIPs.includes(ip)))
                        .map((p) => {
                            return t.button({
                                type: "button",
                                className: "label sm link-primary",
                                title: p.ips.join(", "),
                                onclick: () => addNetworks(p.ips),
                                textContent: "+ " + p.label,
                            });
                        });
                },
            ),
        );
    }

    function tokensCard() {
        return t.section(
            { rid: "tokens", className: "m-b-base" },
            t.div({ className: "txt-lg m-b-sm" }, "Tokens"),
            t.p(
                { className: "txt-hint m-b-sm" },
                "Create one for each app or computer. A token works as your superuser account, but only for MCP.",
            ),
            t.div(
                { className: "list" },
                () => {
                    return data.mcp.tokens.map((token) => {
                        const info = [];
                        if (token.lastSeen) {
                            info.push("Used " + app.utils.toLocalDatetime(token.lastSeen.time).slice(0, 16));
                        }
                        if (token.expires && !token.expired) {
                            info.push("Expires " + app.utils.toLocalDatetime(token.expires).slice(0, 10));
                        }

                        return t.div(
                            { className: "list-item" },
                            t.div(
                                { className: "content" },
                                t.span({ className: "txt-ellipsis" }, token.name),
                                token.readOnly
                                    ? t.span({ className: "label success" }, "Read only")
                                    : t.span({ className: "label warning" }, "Full control"),
                                token.expired ? t.span({ className: "label danger" }, "Expired") : null,
                            ),
                            t.small({ className: "txt-hint" }, info.join(", ")),
                            t.nav(
                                { className: "actions" },
                                t.button(
                                    {
                                        type: "button",
                                        className: "btn sm circle secondary transparent",
                                        ariaLabel: app.attrs.tooltip("Delete"),
                                        onclick: () => deleteToken(token),
                                    },
                                    t.i({ className: "ri-delete-bin-7-line", ariaHidden: true }),
                                ),
                            ),
                        );
                    });
                },
                t.div(
                    { className: "list-item" },
                    t.button(
                        { type: "button", className: "btn secondary block", onclick: newToken },
                        t.i({ className: "ri-add-line", ariaHidden: true }),
                        t.span({ className: "txt" }, "New token"),
                    ),
                ),
            ),
        );
    }

    return t.div(
        { pbEvent: "pageMCPSettings", className: "page", onmount: () => load() },
        settingsSidebar(),
        t.div(
            { className: "page-content full-height" },
            t.header(
                { className: "page-header" },
                t.nav(
                    { className: "breadcrumbs" },
                    t.div({ className: "breadcrumb-item" }, "Settings"),
                    t.div({ className: "breadcrumb-item" }, () => app.store.title),
                ),
            ),
            t.div(
                { className: "wrapper m-b-base" },
                () => {
                    if (!data.mcp) {
                        return t.div({ hidden: () => !data.isLoading, className: "skeleton-loader" });
                    }
                    return [statusCard(), tokensCard(), networksCard()];
                },
            ),
            t.footer({ className: "page-footer" }, app.components.credits()),
        ),
    );
}

function row(label, content, action) {
    return t.div(
        { className: "list-item" },
        t.div(
            { className: "content" },
            t.span({ className: "txt-hint", style: "min-width: 130px" }, label),
            content,
        ),
        action ? t.nav({ className: "actions" }, action) : null,
    );
}

function copyURLButton() {
    return t.button(
        {
            type: "button",
            className: "btn sm secondary",
            onclick: () => {
                app.utils.copyToClipboard(mcpURL());
                app.toasts.success("Copied.");
            },
        },
        t.i({ className: "ri-file-copy-line", ariaHidden: true }),
        t.span({ className: "txt" }, "Copy URL"),
    );
}

function getStatus(mcp) {
    if (!mcp?.enabled) {
        return { label: "Off", className: "" };
    }

    if (!mcp.tokens.some((token) => !token.expired)) {
        return { label: "Needs a token", className: "warning", help: "Create a token to connect." };
    }

    if (!mcp.status.currentIPAllowed) {
        return {
            label: "Your IP is blocked",
            className: "warning",
            help: `Apps on this computer cannot connect because ${mcp.status.currentIP} is not in "Who can connect".`,
        };
    }

    // with a reverse proxy the server can be local only and still accessible from the outside
    if (mcp.status.localOnly && isLoopback(mcp.status.currentIP)) {
        return {
            label: "Ready, only this computer",
            className: "success",
            help:
                "Other computers cannot connect because the server listens only on this one. To allow them, start PocketBase with --http=0.0.0.0:8090 and open this page with the server's IP.",
        };
    }

    return { label: "Ready", className: "success" };
}

function isLoopback(ip) {
    return ip == "::1" || ip?.startsWith("127.");
}

// returns the /24 subnet of a IPv4 address
function myNetwork(ip) {
    const parts = ip?.split(".");
    return parts?.length == 4 && !isLoopback(ip) ? parts.slice(0, 3).join(".") + ".0/24" : "";
}

function lastSeen(tokens) {
    return tokens
        .filter((token) => token.lastSeen)
        .map((token) => ({ time: token.lastSeen.time, ip: token.lastSeen.ip, name: token.name }))
        .sort((a, b) => b.time.localeCompare(a.time))[0];
}
