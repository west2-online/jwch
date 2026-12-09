/*
Copyright 2024 The west2-online Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package jwch

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/west2-online/jwch/constants"
	"github.com/west2-online/jwch/errno"
	"github.com/west2-online/jwch/utils"

	"github.com/antchfx/htmlquery"
	"github.com/go-resty/resty/v2"
	"golang.org/x/net/html"
)

func NewStudent() *Student {
	// 从环境变量加载配置
	config := LoadConfigFromEnv()

	// Disable HTTP/2.0
	// Disable Redirect
	transport := &http.Transport{
		TLSNextProto:    make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}

	// 如果启用了代理，先获取隧道地址再设置代理
	if config.Proxy.Enabled {
		servers, err := config.GetTunnelAddress()
		if err == nil && len(servers) != 0 {
			proxyURL, err := config.GetProxyURL()
			if err == nil {
				transport.Proxy = http.ProxyURL(proxyURL)
			}
		}
	}

	client := resty.New().
		SetTransport(transport).
		SetRedirectPolicy(resty.NoRedirectPolicy()).
		SetTimeout(constants.DefaultTimeout)

	return &Student{
		client: client,
	}
}

func (s *Student) WithLoginData(identifier string, cookies []*http.Cookie) *Student {
	s.Identifier = identifier
	s.cookies = cookies
	s.client.SetCookies(cookies)
	return s
}

// WithUser 携带账号密码，这部分考虑整合到Login中，因为实际上我们不需要这个东西
func (s *Student) WithUser(id, password string) *Student {
	s.ID = id
	s.Password = password
	return s
}

// WithTimeout 设置客户端请求超时时间
func (s *Student) WithTimeout(timeout time.Duration) *Student {
	s.client.SetTimeout(timeout)
	return s
}

func (s *Student) SetIdentifier(identifier string) {
	s.Identifier = identifier
}

func (s *Student) SetCookies(cookies []*http.Cookie) {
	s.cookies = cookies
	s.client.SetCookies(cookies)
}

func (s *Student) ClearLoginData() {
	s.cookies = []*http.Cookie{}
	s.client.Cookies = []*http.Cookie{}
}

func (s *Student) NewRequest() *resty.Request {
	return s.client.R()
}

func (s *Student) GetWithIdentifier(url string) (*html.Node, error) {
	resp, err := s.NewRequest().SetHeader("Referer", constants.JwchReferer).SetQueryParam("id", s.Identifier).Get(url)
	// 会话过期：会直接重定向，但我们禁用了重定向，所以会有error
	if err != nil {
		// 由于评议在重定向后的页面上，所以我们需要处理重定向
		if resp != nil && resp.StatusCode() == 302 {
			redirectURL := resp.Header().Get("Location")
			// 会话过期时教务处会直接 302 到 https://jwcjwxt2.fzu.edu.cn:82/error.asp?id=300
			if strings.Contains(redirectURL, "error.asp") {
				return nil, errno.CookieError
			}
			// 再次访问重定向后的URL（兼容绝对 URL 和相对路径）
			respRedirected, errRedirected := s.NewRequest().
				SetHeader("Referer", constants.JwchReferer).
				SetQueryParam("id", s.Identifier).
				Get(resolveRedirectURL(redirectURL))

			if errRedirected != nil {
				// 仅二次仍触发 302 重定向才视为会话过期，其余归为网络错误并保留 errRedirected
				if respRedirected != nil && respRedirected.StatusCode() == 302 {
					return nil, errno.CookieError
				}
				if errno.IsTimeout(errRedirected) {
					return nil, errno.JwchTimeoutError.WithErr(errRedirected)
				}
				return nil, errno.JwchNetworkError.WithErr(errRedirected)
			}
			return parseJwchResponse(respRedirected.Body())
		}
		if errno.IsTimeout(err) {
			return nil, errno.JwchTimeoutError.WithErr(err)
		}
		return nil, errno.JwchNetworkError.WithErr(err)
	}

	return parseJwchResponse(resp.Body())
}

// PostWithIdentifier returns parse tree for the resp of the request.
func (s *Student) PostWithIdentifier(url string, formData map[string]string) (*html.Node, error) {
	resp, err := s.NewRequest().SetHeader("Referer", constants.JwchReferer).SetQueryParam("id", s.Identifier).SetFormData(formData).Post(url)

	s.NewRequest().EnableTrace()
	// 会话过期：会直接重定向，但我们禁用了重定向，所以会有error
	if err != nil {
		// 由于评议在重定向后的页面上，所以我们需要处理重定向
		if resp != nil && resp.StatusCode() == 302 {
			redirectURL := resp.Header().Get("Location")
			// 会话过期时教务处会直接 302 到 error.asp（如 https://jwcjwxt2.fzu.edu.cn:82/error.asp?id=300）
			if strings.Contains(redirectURL, "error.asp") {
				return nil, errno.CookieError
			}
			// 再次访问重定向后的URL（兼容绝对 URL 和相对路径）
			respRedirected, errRedirected := s.NewRequest().
				SetHeader("Referer", constants.JwchReferer).
				SetQueryParam("id", s.Identifier).
				// 这里不确定应该Get还是Post，但目前Post Method没有会被评议卡的
				Get(resolveRedirectURL(redirectURL))

			if errRedirected != nil {
				// 仅二次仍触发 302 重定向才视为会话过期，其余归为网络错误并保留 errRedirected
				if respRedirected != nil && respRedirected.StatusCode() == 302 {
					return nil, errno.CookieError
				}
				if errno.IsTimeout(errRedirected) {
					return nil, errno.JwchTimeoutError.WithErr(errRedirected)
				}
				return nil, errno.JwchNetworkError.WithErr(errRedirected)
			}
			return parseJwchResponse(respRedirected.Body())
		}
		if errno.IsTimeout(err) {
			return nil, errno.JwchTimeoutError.WithErr(err)
		}
		return nil, errno.JwchNetworkError.WithErr(err)
	}

	return parseJwchResponse(resp.Body())
}

// GetValidateCode 获取验证码
func GetValidateCode(image string) (string, error) {
	// 请求西二服务器，自动识别验证码
	code := verifyCodeResponse{}

	s := NewStudent()
	resp, err := s.NewRequest().SetFormData(map[string]string{
		"validateCode": image,
	}).Post("https://statistics.fzuhelper.w2fzu.com/api/login/validateCode?validateCode")
	if err != nil {
		return "", errno.HTTPQueryError.WithMessage("automatic code identification failed")
	}

	err = json.Unmarshal(resp.Body(), &code)
	if err != nil {
		return "", errno.HTTPQueryError.WithErr(err)
	}
	return code.Message, nil
}

func resolveRedirectURL(redirectURL string) string {
	if strings.HasPrefix(redirectURL, "http://") || strings.HasPrefix(redirectURL, "https://") {
		return redirectURL
	}
	return constants.JwchPrefix + redirectURL
}

func parseJwchResponse(body []byte) (*html.Node, error) {
	text := string(body)
	// 教务处部分页面仍使用 GB2312（校历、处理URL失败）
	if !utf8.Valid(body) {
		decoded, err := utils.ConvertGB2312ToUTF8(body)
		if err != nil {
			return nil, errno.HTMLParseError.WithErr(err)
		}
		text = decoded
	}
	if strings.Contains(text, "重新登录") {
		return nil, errno.CookieError
	}
	// 暂时不清楚「请先对任课教师进行测评」还有没有使用，所以先保留
	if strings.Contains(text, "请先对任课教师进行测评") || strings.Contains(text, "请先对任课教师和教材进行测评") {
		return nil, errno.EvaluationNotFoundError
	}
	doc, err := htmlquery.Parse(strings.NewReader(strings.TrimSpace(text)))
	if err != nil {
		return nil, err
	}
	if strings.Contains(text, "处理URL失败") {
		return nil, errno.HTTPQueryError.WithMessage(normalizedHTMLText(doc))
	}
	return doc, nil
}
